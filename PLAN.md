# ErrorLens — Architecture & MVP Plan

> **ErrorLens** — open-source, self-hosted error & log tracking.
> *Your errors, your servers, your eyes only.*

Status: v1.0 · 2026-11-26 — **Phases 0–3 done, live at errorlens.io**; Phase 4 partly (see "Implementation status" at the end)

---

## 1. Goals

1. **Privacy by construction.** Sensitive data is scrubbed *before* it is written to disk. No telemetry, no phone-home, no third-party scripts in the UI.
2. **Drop-in for existing SDKs.** Teams keep the open-source error SDKs already in their apps and only change the DSN. Every major language works on day one.
3. **One container to run.** `docker run errorlens/errorlens` + Postgres. Runs in ~512 MB RAM for small teams.
4. **One codebase, two deployments.** Self-hosted (single org) and ErrorLens Cloud (paid, multi-tenant) run the same code.
5. **Clean-room implementation.** No code copied from any proprietary or source-available product. Only the public wire protocol (documented by the open-source SDKs) is implemented.

### Non-goals for v1
Session replay, profiling, full APM/tracing UI, native crash (minidump) symbolication, mobile dSYM/ProGuard. (Session replay, profiling and the tracing UI were added later, in phase 16.)

---

## 2. Tech stack (recommended)

| Layer | Choice | Why |
|---|---|---|
| Backend | **Go** | Single static binary, low memory, great concurrency for ingestion, easy Docker image (~30 MB) |
| Database | **PostgreSQL 16+** | Only required dependency. JSONB for payloads, time partitioning for retention, Row-Level Security for multi-tenancy |
| Queue | **Postgres-backed** (`SELECT … FOR UPDATE SKIP LOCKED`) | No Kafka/Redis required. Optional NATS/Redis adapter later for high volume |
| Analytics store (later) | ClickHouse adapter | Opt-in for heavy users; not in MVP |
| Frontend | **React + TypeScript + Vite**, Tailwind | Built into static files and embedded in the Go binary (`embed.FS`) |
| Migrations | `goose` or `golang-migrate` | Plain SQL migrations |
| Packaging | Docker image, docker-compose, Helm chart (later) | |

---

## 3. High-level architecture

```
  Your app (SDK)                 Browser (UI)
          │ envelope/store              │
          ▼                             ▼
 ┌──────────────────────────────────────────────┐
 │              errorlens (single binary)       │
 │                                              │
 │  ┌────────────┐   ┌──────────┐  ┌──────────┐ │
 │  │ Ingest API │──▶│ Scrubber │─▶│  Queue   │ │
 │  │ auth, rate │   │ (PII)    │  │ (PG)     │ │
 │  │ limit, gz  │   └──────────┘  └────┬─────┘ │
 │  └────────────┘                      ▼       │
 │                              ┌──────────────┐│
 │  ┌────────────┐              │  Processor   ││
 │  │  Web API + │              │ normalize,   ││
 │  │  UI (SPA)  │              │ fingerprint, ││
 │  └─────┬──────┘              │ group, store ││
 │        │                     └──────┬───────┘│
 │  ┌─────┴──────┐  ┌───────────┐      │        │
 │  │ Auth/RBAC  │  │ Alerter   │◀─────┘        │
 │  │ Audit log  │  │ email/    │               │
 │  └────────────┘  │ slack/hook│               │
 │                  └───────────┘               │
 └──────────────────────┬───────────────────────┘
                        ▼
                  PostgreSQL
```

The binary can run all roles, or be split with `--role=ingest|worker|web` for scaling. Same image either way.

**Critical rule:** the scrubber runs in the ingest path *before* the event is queued. Raw unscrubbed payloads never touch disk.

---

## 4. Ingestion (SDK protocol compatibility)

### DSN
```
https://<public_key>@errorlens.example.com/<project_id>
```

### Endpoints
| Endpoint | Purpose | MVP |
|---|---|---|
| `POST /api/{project_id}/envelope/` | Modern SDKs (all item types) | ✅ |
| `POST /api/{project_id}/store/` | Legacy SDKs (single event JSON) | ✅ |
| `POST /api/{project_id}/security/` | CSP reports | later |
| `POST /api/{project_id}/minidump/` | Native crashes | no |
| `POST /v1/logs`, `/v1/traces` | OpenTelemetry (OTLP/HTTP) | phase 2 |

### Auth
Accept the key from any of: the SDK auth header, the public-key query param, or the envelope header `dsn` (exact protocol names live in `internal/ingest/protocol.go`). Validate against `project_keys`. Handle CORS for browser SDKs (allowed origins per project).

### Envelope item types
| Item | MVP behavior |
|---|---|
| `event` | Process & store |
| `log` | Process & store |
| `client_report` | Count dropped events (stats) |
| `attachment` | Store (size-limited, scrubbed) — phase 2 |
| `transaction`, `span` | Accept with 200, discard (phase 4) |
| `session`, `sessions` | Accept, aggregate counts — phase 2 |
| `replay_*`, `profile`, `check_in` | Accept with 200, discard |

Always return 200 for well-formed but unsupported items so SDKs don't retry forever. Support `gzip`, `deflate`, `br` request bodies. Enforce max body size (default 1 MB compressed / 20 MB decompressed). Return `429` with `Retry-After` and the SDK rate-limit header when quota is exceeded.

---

## 5. Privacy & security (the product's core promise)

### 5.1 Scrubbing at ingest (default ON)
- **Key denylist** (case-insensitive substring match on any JSON key, headers, cookies, query params, form data, stack-frame local variables): `password, passwd, secret, token, api_key, apikey, auth, authorization, cookie, session, csrf, xsrf, private_key, credit, card, cvv, ssn, iban`.
- **Value patterns** (regex on string values): credit cards (Luhn-validated), JWTs, `Bearer …`, AWS access keys, GitHub/Stripe/Slack tokens, PEM private keys, IBAN, emails (optional), IPv4/IPv6 (optional).
- **IP handling:** per project — store, truncate (/24, /48), or drop.
- **Custom rules** per project: extra keys, regexes, "safe fields" allowlist.
- Replacement value: `[Filtered]`. Record which rules fired (counts only) so users can audit.
- Stack-frame `vars` collection: option to drop entirely.

### 5.2 Encryption
- **In transit:** TLS everywhere (bundled Caddy option in compose for automatic HTTPS).
- **At rest, app-level (optional, recommended for Cloud):** event payloads encrypted with AES-256-GCM using a per-organization data key (DEK). DEKs are wrapped by a master key (KEK) from env var, file, HashiCorp Vault, or AWS/GCP KMS.
- **Cloud BYOK (Enterprise):** customer supplies the KEK; revoking it makes their data unreadable, even to us.
- Searchable metadata (issue title, level, timestamps, tags) stays unencrypted for querying; full payload (stack vars, request, breadcrumbs, extra) is encrypted.

### 5.3 Access
- Passwords: argon2id. Sessions: HttpOnly, Secure, SameSite=Lax cookies. TOTP 2FA. OIDC/SAML SSO (phase 3).
- RBAC: `owner`, `admin`, `member`, `viewer`; project-level team access.
- **Audit log** (append-only): logins, settings changes, key creation, *and every view of a full event payload* (who, when, which event).
- Scoped API tokens for automation.

### 5.4 Trust guarantees
- Zero telemetry. No update-check unless the admin enables it.
- UI loads no external fonts, scripts, or analytics.
- Reproducible builds + signed images (cosign) + SBOM published per release.

---

## 6. Processing: normalization & grouping

1. **Normalize**: fill defaults, cap sizes (message 8 KB, breadcrumbs 100, frames 250), trim strings, parse user-agent into browser/OS tags.
2. **Fingerprint** (first match wins):
   1. SDK-supplied `fingerprint` (supports `{{ default }}` expansion).
   2. Project custom fingerprint rules (e.g. `error.type:DatabaseError -> db-error`).
   3. **Stack trace**: in-app frames only (fallback all frames) → `module/filename + function` per frame, with normalization (strip line numbers, hashes in filenames, anonymous function noise, webpack chunk hashes).
   4. **Exception**: `type` + normalized message (replace numbers, UUIDs, hex, emails, paths with placeholders).
   5. **Message**: normalized `logentry.message` template (prefer un-formatted template).
3. `hash = sha256(components)` → upsert into `issues` by `(project_id, hash)`.
4. Update issue: `last_seen`, `times_seen`, regression detection (resolved issue receives new event → reopen + alert).
5. Store event, tags, and bump hourly counters.

Grouping quality is the hardest part of the product. Build a **test corpus** of real SDK payloads (Python, JS, Node, Java, Go, PHP, .NET, Ruby) early and snapshot-test grouping.

---

## 7. Data model (core tables)

Every tenant-owned table has `org_id` and is protected by Postgres RLS.

```
organizations   (id, name, slug, plan, created_at)
users           (id, email, password_hash, totp_secret, created_at)
memberships     (org_id, user_id, role)
teams / team_members / project_teams
projects        (id, org_id, name, slug, platform, retention_days, scrub_config jsonb)
project_keys    (id, org_id, project_id, public_key, rate_limit, is_active)
issues          (id, org_id, project_id, hash, title, culprit, level, status,
                 first_seen, last_seen, times_seen, assignee_id, first_release, last_release)
events          (id uuid, org_id, project_id, issue_id, timestamp, level, release,
                 environment, platform, tags jsonb, payload bytea/jsonb, received_at)
                 -- PARTITION BY RANGE (received_at), daily
logs            (id, org_id, project_id, timestamp, severity, body, attributes jsonb, trace_id)
                 -- PARTITION BY RANGE (timestamp), daily
issue_counts    (org_id, project_id, issue_id, hour, count)
releases        (id, org_id, project_id, version, created_at)
alert_rules / alert_channels / alert_history
audit_log       (id, org_id, actor_id, action, target, ip, created_at)  -- append-only
usage_counters  (org_id, project_id, day, events_accepted, events_dropped, logs_bytes)
job_queue       (id, kind, payload, run_at, attempts, locked_until)
```

**Retention:** drop whole daily partitions older than `retention_days` (cheap, no vacuum storm).
**RLS:** each request does `SET LOCAL app.org_id = …`; policies `USING (org_id = current_setting('app.org_id')::bigint)`. A bug in app code can't leak across tenants.

---

## 8. Multi-tenancy & ErrorLens Cloud

| Tier | Isolation |
|---|---|
| Self-hosted | One org (or many, if they want) — same schema |
| Cloud Starter/Team | Shared database, RLS per org, per-org DEK encryption |
| Cloud Enterprise | Dedicated database (or dedicated cluster/region), BYOK, SSO |

Cloud-only extras (kept in a separate private module or config flags — the open-source core stays complete):
- Stripe billing, plans, usage metering from `usage_counters`
- Per-org quotas & rate limits enforced at ingest
- Org signup, email verification, abuse protection
- Data region selection (EU / US)

**Pricing idea (simple, predictable):** flat monthly tiers by event volume, no separate meters for every feature. Self-hosted is free forever.

---

## 9. UI (MVP screens)

1. Login / signup / 2FA
2. Projects list + "Setup" page showing the DSN and copy-paste SDK snippet per platform
3. **Issues list**: filters (status, level, environment, release, time), search, sort by last seen / frequency, sparkline
4. **Issue detail**: title, counts chart, tags breakdown, latest event with stack trace (in-app frames highlighted, context lines), breadcrumbs, request, user, contexts; prev/next event; resolve / ignore / assign
5. **Logs explorer**: time range, severity, full-text search, attribute filters, live tail
6. Alerts: rules + channels (email, Slack, Discord, generic webhook)
7. Settings: members & roles, project keys, scrubbing rules (with "test a payload" preview), retention, audit log viewer

---

## 10. Configuration & deployment

```bash
docker run -d -p 8000:8000 \
  -e ERRORLENS_DATABASE_URL=postgres://… \
  -e ERRORLENS_SECRET_KEY=… \
  -e ERRORLENS_PUBLIC_URL=https://errors.example.com \
  errorlens/errorlens:latest
```

- `docker-compose.yml` with Postgres (+ optional Caddy for TLS).
- First boot: run migrations automatically, print one-time admin setup link.
- Config: env vars, optional `errorlens.yaml`.
- Health: `/healthz`, `/readyz`; Prometheus `/metrics` (local only, off by default).
- Backups: documented `pg_dump` recipe + optional built-in scheduled backup to S3-compatible storage.
- Helm chart in phase 3.

**Performance targets (to validate with load tests):** 512 MB RAM idle footprint; ≥ 500 events/s on 2 vCPU + Postgres; p99 ingest latency < 50 ms (ingest only enqueues).

---

## 11. Repository layout

```
errorlens/
├── cmd/errorlens/          # main.go (serve, migrate, createuser, …)
├── internal/
│   ├── ingest/             # HTTP endpoints, envelope parser, auth, rate limit
│   ├── scrub/              # PII scrubber + rules
│   ├── process/            # normalize, fingerprint, grouping
│   ├── store/              # Postgres repositories, RLS session handling
│   ├── queue/              # PG-backed job queue
│   ├── alert/              # rules engine + channels
│   ├── auth/               # users, sessions, RBAC, 2FA, audit
│   ├── crypto/             # DEK/KEK envelope encryption
│   ├── api/                # JSON API for the UI
│   └── config/
├── migrations/
├── web/                    # React app (embedded at build)
├── testdata/sdk-payloads/  # real SDK envelopes per language for tests
├── deploy/                 # Dockerfile, compose, helm
└── docs/
```

---

## 12. Roadmap

### Phase 0 — Foundation (≈2 weeks)
- Repo, CI (lint, test, build image), license, CONTRIBUTING, SECURITY.md
- Config, Postgres connection, migrations, RLS scaffolding, job queue
- Auth (users, orgs, sessions), minimal UI shell

### Phase 1 — Errors MVP (≈6–8 weeks) → **first public release v0.1**
- Envelope + store endpoints, DSN auth, CORS, compression, size limits
- Scrubber with default rules + per-project config
- Normalization, fingerprinting, issue grouping, regression detection
- Issues list + issue detail UI, resolve/ignore/assign
- Email + Slack + webhook alerts (new issue, regression, spike)
- Retention via partition dropping, audit log
- Docker image + compose, docs site on errorlens.io
- Test with official SDKs: Python, JavaScript (browser + Node), Go, PHP, Java

### Phase 2 — Logs & developer workflow (≈6 weeks)
- `log` envelope items + OTLP logs ingestion, logs explorer, live tail
- Releases, environments, "first seen in release"
- **JavaScript source maps** (upload via our own CLI, compatible with existing upload tooling)
- Attachments, session counts / crash-free rate
- App-level payload encryption (DEK/KEK)

### Phase 3 — ErrorLens Cloud (≈6–8 weeks)
- Org signup, Stripe billing, quotas, usage dashboard
- SSO (OIDC/SAML), BYOK, data regions
- Horizontal scaling (`--role` split), Helm chart, load testing
- Security audit / pentest before launch

### Phase 4 — Beyond
- Traces & performance (OTLP traces, transactions), ClickHouse adapter
- Uptime/cron monitors
- AI-free-by-default "suggested root cause" (local models only, opt-in)
- More SDK-specific symbolication (ProGuard, dSYM)

---

## 13. Open decisions

| # | Decision | Recommendation |
|---|---|---|
| 1 | **License** | **AGPL-3.0** for the server (stops others reselling a closed hosted copy, keeps it truly open source) + MIT for any CLI/SDK helpers. Alternative: Apache-2.0 for maximum adoption, accepting that clouds could resell it. |
| 2 | Backend language | Go (fast to build, tiny image). Rust only if the team already knows it. |
| 3 | Cloud-only code | Keep in a private repo/module behind interfaces; open core stays feature-complete for self-hosters. |
| 4 | Own SDKs? | Phase 1–2: reuse the existing MIT-licensed SDKs + OpenTelemetry. Later: publish ErrorLens-branded SDK packages (MIT allows forking/renaming) so setup docs only show ErrorLens names. |
| 5 | Contributor agreement | Use DCO (sign-off), not a CLA, to build community trust. |

---

## 14. Risks

| Risk | Mitigation |
|---|---|
| Grouping quality worse than incumbents → noisy issues | Real-payload test corpus, snapshot tests, user-editable fingerprint rules, merge/unmerge issues |
| Upstream SDK protocol changes | Protocol is versioned and SDKs stay backward compatible; integration tests pinned to SDK versions in CI |
| Trademark / affiliation confusion | Never use other products' names or logos anywhere in ErrorLens; own brand, own UI design |
| Postgres limits at high volume | Partitioning, batching inserts, COPY; ClickHouse adapter for large users |
| Security bug undermines the privacy brand | Scrub-before-disk invariant tested, RLS, fuzzing the envelope parser, external audit before Cloud launch, bug bounty |
| Domain not yet purchased | Buy errorlens.io before any public announcement |


---

## 15. Implementation status (2026-11-26)

| Phase | Status | Notes |
|---|---|---|
| 0 — Foundation | ✅ Done | Go + Postgres, migrations, RLS, job queue, auth, UI shell, Docker, CI |
| 1 — Errors MVP | ✅ Done | Ingest (envelope/store), scrubbing, grouping, regressions, issues UI, alerts (email/Slack/Discord/webhook), members & invitations, privacy settings, audit log |
| 2 — Logs & workflow | ✅ Done | SDK + OTLP logs, releases, JS source maps + upload CLI, API tokens, payload encryption at rest |
| 3 — Hosted | ✅ Done, live | errorlens.io (organization subdomains, sign-up, email via Resend), quotas & usage, plan catalog (no limit only on self-hosted servers), admin console, TOTP 2FA, OIDC SSO, web/worker roles, Helm chart. Stripe code ready but not configured |
| 4 — Beyond | ✅ Partly | Transactions/spans (SDK + OTLP), performance page, trace view, cron + uptime monitors. Not done: ClickHouse adapter, ProGuard/dSYM symbolication, session replay, profiling |

### Released
- Server image `errorlens/errorlens` 1.0.0 (Docker Hub and `ghcr.io/errorlenshq/errorlens`, amd64 + arm64, SBOM and provenance).
- Own SDKs, no dependencies: Python `errorlens` 1.0.1 (PyPI), JavaScript `@errorlenshq/core|node|browser` 1.0.4 (npm, provenance), in `errorlenshq/errorlens-python` and `errorlenshq/errorlens-javascript`.
- Website and docs at errorlens.io (Search Console verified); first real integration: band.pk.

### Next: launch readiness
- [x] Fuzz the parsers that read untrusted input (envelope, store, OTLP, scrubbing). 13 Go fuzz targets
  (ingest, process, scrub, logs, perf, monitor, sourcemap, jsonsafe). Found and fixed: any U+0000 in an event,
  log or span failed the request with a 503 that SDKs retry forever (Postgres can't store it; now U+FFFD), and
  NUL bytes reaching source-map lookups.
- [x] Load test against the targets in §10 (2026-11-26; ErrorLens on 2 vCPU / 512 MB, Postgres 17 on its own
  2 vCPU, Docker Desktop on macOS, realistic gzipped Python error envelopes over 6 projects):
  - Idle memory: **25–30 MB** (target 512 MB). Under load: 22–37 MB.
  - Before the fixes the server was OOM-killed at 512 MB within 10 s of 500 events/s (a gzip writer per
    ingest response), and every enqueue waited in line on Postgres's global NOTIFY lock (p50 1.1 s).
  - Fixed: no compression on ingest replies; coalesced job notifications; job claims use an index scan
    (240 ms → 8 ms per claim under churn); aggressive autovacuum on `jobs`; 16 workers by default
    (`ERRORLENS_WORKERS`); scrubber no longer builds a Replacer per key; release rows updated once a minute;
    async commit for idempotent event processing.
  - 500 events/s for 1–2 minutes: every event accepted and processed in real time (backlog < 130),
    ingest p50 7–11 ms, p95 23–30 ms, **p99 50–56 ms** (target 50 ms — borderline).
  - 500 events/s for 5 minutes: every event accepted (148,930 / 148,930) and stored, but processing ran at
    ~330/s while ingest competed for Postgres CPU; the backlog peaked at 41k and cleared 45 s after the load
    stopped (~900/s). p99 rose to 243 ms. 300 events/s: p99 50 ms.
- [x] Reach 500 events/s sustained (2026-11-30). Two changes, each measured on the same stack:
  - Events no longer update their issue row (9 indexes, indexed counters, never HOT: busy issues piled up
    tens of thousands of dead versions). Each event appends a row to `issue_pending` (no key, no index, so
    inserts never wait on each other); a worker folds it into `issues` every second. The API adds the
    buffered events on read, so counts stay exact. Regressions still update the issue directly.
  - Job payloads are stored as bytes, not jsonb: Postgres no longer parses every ingested event and renders
    it back on claim. Per-event processing statement 2.8 ms → 1.4 ms; job insert 0.35 → 0.2 ms.
  - Tried and dropped: per-statement custom plans (to prune event partitions) halved throughput.
  - Result, 5 minutes at 500 events/s: backlog never above 188, empty when the load stopped; 149,711 of
    149,711 events stored; ingest p50 7.5 ms, p95 22 ms, **p99 53 ms**; ErrorLens 34–38 MB. Before: backlog
    peaked at 41k, p99 243 ms. Drain-only: 520–540 events/s (v1.1.0: ~500).
  - Postgres (2 vCPU) is still the busy side; p99 is a few ms over the 50 ms target on this rig (Docker
    Desktop on macOS, slow fsync).
- [x] Prometheus `/metrics` (local only), scheduled backups to S3-compatible storage, `errorlens.yaml` (§16.0).

### Not done / needs the owner
- Stripe account, price IDs and webhook secret for paid plans (code is ready, untested against live Stripe).
- Alert channels and rules on the hosted org (none configured yet).
- External security review and bug bounty before promoting the hosted service widely.
- Later features: merge/unmerge issues, session counts / crash-free rate, attachments, SAML (OIDC covers most identity providers).

## 16. Feature roadmap: complete error monitoring (2026-12-03)

Goal: everything a team needs to find, trace and fix an error quickly — the full feature set of the
established hosted products, plus extras — collecting as much context as possible while scrubbing secrets
before storage. Ordered by how much each item shortens the path from "an error happened" to "it's fixed".
Each item ships with tests against a real Postgres (0 skipped) and docs.

### 16.0 In flight (finish first)
- [x] Email providers for self-hosters: SMTP plus HTTP APIs (SendGrid, Resend, Amazon SES, Postmark,
  Mailgun, Brevo); `errorlens email-test`; admin "send test email". Docs at /docs/email/.
- [x] Deep tests: email sending (fake SMTP server and provider APIs, SigV4 against AWS's example, timeouts,
  header injection), roles on every org route, cross-org access by ID, role escalation, API tokens,
  invitation lifecycle. Found and fixed: invitation links could take over an address (b44f4f1); API tokens
  outlived their creator's access and reached account routes (6d32f12).
- [x] Prometheus `/metrics` (own listener, off by default), `errorlens.yaml` (env wins, typos rejected),
  backups (Compose `backup` profile: daily `pg_dump`, rotation, S3-compatible upload; tested with a real
  dump → MinIO upload → restore). Built-in backups inside the server image would need `pg_dump` in it
  (distroless today): owner decision.

### 16.1 Security hardening (continuous; nothing is unbreakable, so: layered defences + audits)
- [x] Route-by-route authorization matrix test: every endpoint × every role × another org's IDs
  (`internal/api/authz_test.go`; extend it with every new route).
- [x] RLS coverage check: every tenant table has a policy (test fails when a new table lacks one). Found
  org_keys without RLS (the app role had no grants); RLS now denies it anyway.
- [x] Session security: list sessions (device, address, last active), sign out one or all others; password
  and 2FA changes sign out other sessions.
- [x] Org-enforced 2FA (owner must use it first); new sign-in alerts (browser + /24 or /48 network).
  Lockout backoff already exists (per-IP and per-email login limits).
- [x] CSP and XSS review: no path found (event data only rendered as text, no data-built links). CSP adds
  script-src/object-src; HSTS on https; COOP/CORP on the dashboard; CI fails on unsafe UI constructs.
- [x] SSRF review: connect-time IP check already covered DNS rebinding and redirects; the blocklist gained
  0.0.0.0/8, NAT64/6to4/Teredo, special-purpose ranges and Azure's platform address.
- [x] Dependency and image scanning in CI (govulncheck, npm audit, Trivy). Fixed 14 Go standard library
  vulnerabilities (Go 1.27.4) and go-jose CVE-2026-116587. Releases already carry SBOM and provenance.
- [x] API token scopes (read, issues:write, releases:write, admin) and expiry; tokens are hashed, tied to
  their creator's current membership and role, and limited to organization routes.
- [x] Encryption key rotation: ERRORLENS_ENCRYPTION_KEY_PREVIOUS (keys move to the new master key as
  they're used, compare-and-swap) and `errorlens rotate-encryption-key` (re-wrap all, verify each, all or
  nothing). Tested with the real binary: encrypt with A, rotate to B, read with B alone, A refused.
- [x] Ingest abuse: per-key rate limits, inbound filters (extensions, localhost, crawlers, message and
  release patterns), spike protection (orgs with a quota). Docs: /docs/filters-and-limits/.
- [ ] External penetration test and a public security.txt / disclosure policy (needs the owner).

### 16.2 Issue workflow
- [x] Assignees and "assigned to me"; ownership rules (path/URL/tag → owner, auto-assign). (Team assignees come with teams in 16.6.)
- [x] Comments and an activity timeline per issue (status changes, assignments, regressions, releases).
- [x] Priority (high/medium/low, set automatically from level and handled/unhandled, editable).
- [x] Archive with conditions: until escalating, for N events, for a duration, forever; escalation detection.
- [x] Resolve in next release; regression detection against the resolving release. ("In a commit": `Fixes EL-123` in a release's commits, 16.3.)
- [x] Merge and unmerge issues.
- [x] Per-project grouping rules (fingerprint rules: matchers -> fingerprint, with {{ default }}).
- [x] Search language (`is:`, `level:`, `release:`, `environment:`, `user.email:`, `tag:value`, `!`, ranges),
  saved views, environment filter, bulk actions.
- [x] Per-issue tag distribution (top values with share), users affected, first/last release, sparklines.
- [x] Similar issues (by stack-trace shape, location and error type), with merge from the list.

### 16.3 More data to trace errors
- [x] User feedback: API, envelope items (widget, user_report), crash-report form; linked to the error. (A widget in our own browser SDK is SDK work.)
- [x] Attachments (envelope `attachment` items): stored (encrypted with a key), size limits, per-project switch, safe download and text preview.
- [x] Release health: sessions → crash-free users and sessions per release; adoption. (Session tracking in our own SDKs is SDK work.)
- [x] Web vitals (LCP, INP, CLS, FCP, TTFB) from the browser SDK; page performance views with a performance score.
- [x] Performance issues detected from spans: N+1 queries, slow DB queries, consecutive HTTP calls,
  large payloads, render-blocking assets. (Database spans in our own SDKs are SDK work.)
- [x] Insights views: database queries, outgoing HTTP, caches, queues, LLM/AI calls (tokens, cost, latency). (Cost as reported by the SDK.)
- [x] Custom metrics (counters, gauges, distributions) with tags, in both SDKs. (Alerting on them: metric alerts, 16.5.)
- [x] Session replay (rrweb-based, privacy masking on by default) linked from errors.
- [x] Profiling (sampling profiles from SDKs), flame graphs, linked to slow transactions.
- [x] Deploy and commit tracking; suspect commits; source-code links from stack frames; "Fixes EL-123" in a commit resolves the issue.
- [x] CSP violation reports as events (report-uri and Reporting API), extension noise dropped.

### 16.4 Explore and dashboards
- [x] Explore: query builder over errors, transactions, spans and logs (group by, aggregates, filters, charts).
- [x] Dashboards with custom widgets (from Explore queries and custom metrics), shared per organization.
- [x] Stats and usage page (accepted/dropped/filtered by category and project, and what SDKs discarded).

### 16.5 Alerts and integrations
- [x] Metric alerts (error counts, p95, failure rate, crash-free rate, custom metrics) with warning/critical thresholds.
- [x] Alert destinations: PagerDuty, Opsgenie (trigger and resolve), Microsoft Teams, Telegram.
- [x] Integrations: GitHub and GitLab (repositories, suspect commits, create issue, stack links), Jira,
  Linear (create and link issues; API tokens, encrypted).
- [x] Per-user notification settings (assigned, comments, regressions by email).
- [x] Data forwarding (webhook, S3 with SigV4, Splunk-compatible HEC).

### 16.6 Organization and access
- [x] Teams (project access per team, enforced by row-level security); org API tokens with roles, scopes and expiry serve as service accounts.
- [x] SAML 2.0 sign-in (signed assertions, SP-initiated only) and SCIM 2.0 user provisioning per organization (OIDC exists).
- [x] Close account / delete organization (closed at once, purged in the background) with a full JSON-lines export.

### 16.7 Beyond (extras)
- [x] Opt-in root-cause and fix suggestions with the customer's own model key or a local model (any
  OpenAI-compatible API); never on by default, only stack trace and message are sent.
- [x] Error budgets / SLOs from transactions (availability and latency, burn rates).
- [x] Public status page from uptime monitors (HTML and JSON, monitored URLs kept private).
- [ ] Mobile/native: ProGuard and dSYM symbolication, minidumps.

### 16.8 Operator admin panel (website, not the server image)
- [x] Separate operator accounts (password + authenticator code, codes single-use), on a secret path of the
  Next.js site, talking to Postgres directly. Overview, organizations (plan, suspend, delete), users (set
  password, disable, sign out, reset 2FA, verify email, delete), custom plans, background jobs, server-wide
  audit log. Every change audited; deleting and password changes need a fresh code.
- [x] The ErrorLens server enforces disabled accounts, suspended organizations and plan limits; it has no
  instance admin pages of its own.
