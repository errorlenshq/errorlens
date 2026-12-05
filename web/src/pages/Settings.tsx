import { usePaged } from "../paged";
import { FormEvent, useCallback, useEffect, useState } from "react";
import { api, CodeMapping, Forwarder, Team, Repository, InboundFilters, ProjectKey, RateLimit, AuditEntry, Invitation, Member, Organization, Project, ProjectRules, ProjectSettings } from "../api";
import { linkProps, navigate, base } from "../router";
import { TimeAgo } from "../ui";
import { TokensSection } from "./Tokens";
import { BillingSection } from "./Billing";
import { StatsSection } from "./Stats";
import { AISettingsSection, IntegrationsSection } from "./Integrations";

const PLATFORMS = ["javascript", "node", "python", "go", "java", "php", "ruby", "dotnet", "rust", "react-native", "flutter", "android", "apple", "other"];

export function SettingsPage({ org, tab, project }: { org: Organization; tab: string; project?: string }) {
  const isAdmin = org.role === "owner" || org.role === "admin";
  const tabs = [["members", "Members"], ["teams", "Teams"], ["projects", "Projects"], ["stats", "Stats"], ...(isAdmin ? [["integrations", "Integrations"], ["tokens", "API tokens"]] as const : []), ...(org.role === "owner" ? [["security", "Security"], ["billing", "Usage & billing"]] as const : []), ["audit", "Audit log"]] as const;
  return (
    <>
      <div className="page-head"><h1>Settings</h1></div>
      <div className="segmented" role="tablist">
        {tabs.map(([t, label]) => (
          <a key={t} role="tab" aria-selected={tab === t} className={`seg ${tab === t ? "on" : ""}`} {...linkProps(`${base(org.slug)}/settings/${t}`)}>{label}</a>
        ))}
      </div>
      {tab === "projects" ? (project ? <ProjectSettingsForm org={org.slug} slug={project} /> : <ProjectPicker org={org.slug} />) :
        tab === "audit" ? <AuditLog org={org.slug} /> : tab === "stats" ? <StatsSection org={org.slug} /> : tab === "integrations" ? <><IntegrationsSection org={org.slug} /><AISettingsSection org={org.slug} /></> : tab === "tokens" ? <TokensSection org={org.slug} /> : tab === "billing" ? <BillingSection org={org.slug} /> : tab === "security" ? <SecuritySection org={org.slug} /> : tab === "teams" ? <TeamsSection org={org.slug} isAdmin={isAdmin} /> : <Members org={org} />}
    </>
  );
}

function ProjectPicker({ org }: { org: string }) {
  const [projects, setProjects] = useState<Project[]>([]);
  useEffect(() => { api.projects(org).then(setProjects).catch(() => {}); }, [org]);
  return (
    <section className="card">
      <h2>Choose a project</h2>
      {projects.length === 0 && <p className="muted">No projects.</p>}
      <ul className="rows">
        {projects.map((p) => (
          <li key={p.id} className="row-item">
            <a className="link" {...linkProps(`${base(org)}/settings/projects/${p.slug}`)}><strong>{p.name}</strong></a>
            <span className="badge">{p.platform}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ProjectSettingsForm({ org, slug }: { org: string; slug: string }) {
  const [ps, setPs] = useState<ProjectSettings | null>(null);
  const [sensitive, setSensitive] = useState("");
  const [safe, setSafe] = useState("");
  const [filterMessages, setFilterMessages] = useState("");
  const [filterReleases, setFilterReleases] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");

  const load = useCallback(() => {
    api.projectSettings(org, slug).then((p) => {
      setPs(p);
      setSensitive(p.sensitiveFields.join(", "));
      setSafe(p.safeFields.join(", "));
      setFilterMessages(p.filters.errorMessages.join("\n"));
      setFilterReleases(p.filters.releases.join("\n"));
    }).catch((e) => setError(e.message));
  }, [org, slug]);
  useEffect(load, [load]);

  if (!ps) return error ? <p className="error">{error}</p> : <p className="muted">Loading…</p>;
  const list = (s: string) => s.split(",").map((x) => x.trim()).filter(Boolean);
  const lines = (s: string) => s.split("\n").map((x) => x.trim()).filter(Boolean);
  const setFilter = (k: keyof InboundFilters, v: boolean) => setPs({ ...ps, filters: { ...ps.filters, [k]: v } });

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setMsg(""); setError("");
    try {
      await api.saveProjectSettings(org, slug, {
        name: ps.name, platform: ps.platform, retentionDays: ps.retentionDays, scrubDefaults: ps.scrubDefaults,
        scrubIp: ps.scrubIp, sensitiveFields: list(sensitive), safeFields: list(safe),
        filters: { ...ps.filters, errorMessages: lines(filterMessages), releases: lines(filterReleases) },
        storeAttachments: ps.storeAttachments, storeReplays: ps.storeReplays, detectPerformanceIssues: ps.detectPerformanceIssues,
      });
      setMsg("Saved.");
    } catch (err) { setError((err as Error).message); }
  };

  return (
    <>
      <a className="back muted" {...linkProps(`${base(org)}/settings/projects`)}>← All projects</a>
      <form className="card form-grid" onSubmit={save}>
        <h2>General</h2>
        <label>Name<input value={ps.name} onChange={(e) => setPs({ ...ps, name: e.target.value })} required /></label>
        <label>Platform
          <select value={ps.platform} onChange={(e) => setPs({ ...ps, platform: e.target.value })}>
            {PLATFORMS.map((p) => <option key={p}>{p}</option>)}
          </select>
        </label>
        <label>Keep events for (days)
          <input type="number" min={1} max={3650} value={ps.retentionDays} onChange={(e) => setPs({ ...ps, retentionDays: Number(e.target.value) })} />
        </label>

        <h2>Privacy</h2>
        <p className="muted small">These rules run on the server before anything is stored. Filtered values never reach the database.</p>
        <label className="inline">
          <input type="checkbox" checked={ps.scrubDefaults} onChange={(e) => setPs({ ...ps, scrubDefaults: e.target.checked })} />
          Remove passwords, tokens, API keys, cookies, card numbers and other secrets (recommended)
        </label>
        <label>User IP addresses
          <select value={ps.scrubIp} onChange={(e) => setPs({ ...ps, scrubIp: e.target.value as ProjectSettings["scrubIp"] })}>
            <option value="truncate">Truncate (203.0.113.0) — recommended</option>
            <option value="drop">Don't store</option>
            <option value="keep">Store in full</option>
          </select>
        </label>
        <label>Also remove these fields
          <input placeholder="e.g. national_id, date_of_birth" value={sensitive} onChange={(e) => setSensitive(e.target.value)} />
        </label>
        <label>Never remove these fields
          <input placeholder="e.g. session_count" value={safe} onChange={(e) => setSafe(e.target.value)} />
        </label>
        <label className="inline">
          <input type="checkbox" checked={ps.storeAttachments} onChange={(e) => setPs({ ...ps, storeAttachments: e.target.checked })} />
          Store files the SDK attaches to errors (log files, screenshots). Files can&apos;t be scrubbed, so turn this off if they may hold personal data.
        </label>
        <label className="inline">
          <input type="checkbox" checked={ps.storeReplays} onChange={(e) => setPs({ ...ps, storeReplays: e.target.checked })} />
          Store session replays. The browser SDK masks text and inputs before recording, but a recording is a copy of what the visitor saw.
        </label>

        <h2>Performance issues</h2>
        <label className="inline">
          <input type="checkbox" checked={ps.detectPerformanceIssues} onChange={(e) => setPs({ ...ps, detectPerformanceIssues: e.target.checked })} />
          Find slow patterns in traces (N+1 queries, slow queries, consecutive HTTP calls, large responses, render-blocking assets) and open issues for them
        </label>

        <h2>Inbound filters</h2>
        <p className="muted small">
          Error events that match are dropped when they arrive: not stored, not counted against your quota, and
          shown as filtered in usage.
        </p>
        <label className="inline">
          <input type="checkbox" checked={ps.filters.browserExtensions} onChange={(e) => setFilter("browserExtensions", e.target.checked)} />
          Errors caused by browser extensions
        </label>
        <label className="inline">
          <input type="checkbox" checked={ps.filters.localhost} onChange={(e) => setFilter("localhost", e.target.checked)} />
          Events from localhost (local development)
        </label>
        <label className="inline">
          <input type="checkbox" checked={ps.filters.webCrawlers} onChange={(e) => setFilter("webCrawlers", e.target.checked)} />
          Web crawlers and bots (search engines, SEO tools, monitors)
        </label>
        <label>Ignore errors whose message matches (one per line, * matches anything)
          <textarea rows={3} placeholder={"*ResizeObserver loop*\nNetworkError when attempting to fetch resource."} value={filterMessages} onChange={(e) => setFilterMessages(e.target.value)} />
        </label>
        <label>Ignore errors from these releases (one per line, * matches anything)
          <textarea rows={2} placeholder={"*-dev\nstaging@*"} value={filterReleases} onChange={(e) => setFilterReleases(e.target.value)} />
        </label>
        <div className="row">
          <button>Save changes</button>
          {msg && <span className="ok-text">{msg}</span>}
          {error && <span className="error">{error}</span>}
        </div>
      </form>

      <IssueRules org={org} slug={slug} />
      <SourceCode org={org} slug={slug} />
      <Forwarding org={org} slug={slug} />

      <section className="card">
        <h2>Client keys (DSN)</h2>
        <ul className="rows">
          {ps.keys.map((k) => (
            <li key={k.id} className="row-item wrap">
              <strong>{k.label}</strong>
              {!k.active && <span className="badge warn">disabled</span>}
              <code className="mono ellipsis grow">{k.dsn}</code>
              <KeyRateLimit org={org} project={slug} k={k} onSaved={load} />
              <button className="ghost" onClick={async () => { await api.setKeyActive(org, slug, k.id, !k.active); load(); }}>
                {k.active ? "Disable" : "Enable"}
              </button>
            </li>
          ))}
        </ul>
        <button className="ghost" onClick={async () => { await api.createKey(org, slug, ""); load(); }}>Generate new key</button>
      </section>

      <section className="card danger-zone">
        <h2>Danger zone</h2>
        <p className="muted small">Deleting a project removes all its issues and events permanently.</p>
        <button className="danger-btn" onClick={async () => {
          if (!confirm(`Delete ${ps.name} and all its data? This cannot be undone.`)) return;
          await api.deleteProject(org, slug);
          navigate(`${base(org)}/settings/projects`);
        }}>Delete project</button>
      </section>
    </>
  );
}

function Members({ org }: { org: Organization }) {
  const [data, setData] = useState<{ members: Member[]; invitations: Invitation[] } | null>(null);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState("member");
  const [link, setLink] = useState("");
  const [error, setError] = useState("");
  const isAdmin = org.role === "owner" || org.role === "admin";
  const load = useCallback(() => { api.members(org.slug).then(setData).catch((e) => setError(e.message)); }, [org.slug]);
  useEffect(load, [load]);

  const act = async (fn: () => Promise<unknown>) => {
    setError("");
    try { await fn(); load(); } catch (e) { setError((e as Error).message); }
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(""); setLink("");
    try {
      const r = await api.invite(org.slug, email, role);
      if (r.link && !r.emailed) setLink(r.link);
      setEmail("");
      load();
    } catch (err) { setError((err as Error).message); }
  };

  return (
    <>
      {isAdmin && (
        <form className="card row" onSubmit={submit}>
          <input type="email" aria-label="Email" placeholder="teammate@example.com" required value={email} onChange={(e) => setEmail(e.target.value)} />
          <select aria-label="Role" value={role} onChange={(e) => setRole(e.target.value)}>
            {org.role === "owner" && <option value="owner">Owner</option>}
            <option value="admin">Admin</option>
            <option value="member">Member</option>
            <option value="viewer">Viewer</option>
          </select>
          <button>Invite</button>
          {link && (
            <p className="small grow">Email isn't configured, so share this invitation link (valid 7 days):<br /><code className="mono">{link}</code></p>
          )}
          {error && <p className="error">{error}</p>}
        </form>
      )}
      <section className="card">
        <h2>Members</h2>
        <ul className="rows">
          {data?.members.map((m) => (
            <li key={m.userId} className="row-item">
              <strong>{m.name || m.email}</strong>
              <span className="muted">{m.email}</span>
              <span className="spacer" />
              {isAdmin ? (
                <>
                  <select aria-label={`Role for ${m.email}`} value={m.role} onChange={(e) => act(() => api.setMemberRole(org.slug, m.userId, e.target.value))}>
                    {["owner", "admin", "member", "viewer"].map((r) => <option key={r} value={r}>{r}</option>)}
                  </select>
                  <button className="ghost danger" onClick={() => confirm(`Remove ${m.email}?`) && act(() => api.removeMember(org.slug, m.userId))}>Remove</button>
                </>
              ) : <span className="badge">{m.role}</span>}
            </li>
          ))}
          {data?.invitations.map((i) => (
            <li key={i.email} className="row-item">
              <span className="muted">{i.email}</span>
              <span className="badge">invited · {i.role}</span>
              <span className="spacer" />
              {isAdmin && <button className="ghost" onClick={() => act(() => api.revokeInvite(org.slug, i.email))}>Revoke</button>}
            </li>
          ))}
        </ul>
        {!isAdmin && error && <p className="error">{error}</p>}
      </section>
    </>
  );
}

function AuditLog({ org }: { org: string }) {
  const { items: entries, error, pager } = usePaged<AuditEntry>((after) => api.auditLog(org, after?.id), [org]);
  if (error) return <p className="error">{error}</p>;
  return (
    <section className="card">
      <h2>Audit log</h2>
      <p className="muted small">Every sign-in, settings change and every time someone opens a full event is recorded here. Entries can't be edited or deleted.</p>
      <table className="kv">
        <tbody>
          {entries?.map((e) => (
            <tr key={e.id}>
              <td className="nowrap"><TimeAgo iso={e.createdAt} /></td>
              <td>{e.actorEmail ?? "system"}</td>
              <td className="mono">{e.action}</td>
              <td className="mono ellipsis">{e.target}</td>
              <td className="muted">{e.ip}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {pager}
    </section>
  );
}

const WINDOWS: [number, string][] = [[60, "minute"], [3600, "hour"], [86400, "day"]];

// KeyRateLimit shows and edits a DSN key's own rate limit.
function KeyRateLimit({ org, project, k, onSaved }: { org: string; project: string; k: ProjectKey; onSaved: () => void }) {
  const [editing, setEditing] = useState(false);
  const [count, setCount] = useState(k.rateLimit ? String(k.rateLimit.count) : "");
  const [win, setWin] = useState(k.rateLimit?.window ?? 60);
  const [error, setError] = useState("");
  const label = k.rateLimit
    ? `${k.rateLimit.count.toLocaleString()} events per ${WINDOWS.find(([s]) => s === k.rateLimit!.window)?.[1] ?? `${k.rateLimit.window}s`}`
    : "no key limit";
  const save = async (limit: RateLimit | null) => {
    setError("");
    try { await api.setKeyRateLimit(org, project, k.id, limit); setEditing(false); onSaved(); } catch (e) { setError((e as Error).message); }
  };
  if (!editing) return <button className="link-btn small" title="Rate limit for this key" onClick={() => setEditing(true)}>{label}</button>;
  return (
    <span className="row">
      <input type="number" min={1} aria-label="Events" placeholder="events" value={count} onChange={(e) => setCount(e.target.value)} style={{ width: 100 }} />
      <select aria-label="Per" value={win} onChange={(e) => setWin(Number(e.target.value))}>
        {WINDOWS.map(([s, name]) => <option key={s} value={s}>per {name}</option>)}
      </select>
      <button className="small" onClick={() => save(count ? { count: Number(count), window: win } : null)}>Save</button>
      {k.rateLimit && <button className="ghost small" onClick={() => save(null)}>Remove</button>}
      <button className="ghost small" onClick={() => setEditing(false)}>Cancel</button>
      {error && <span className="error">{error}</span>}
    </span>
  );
}

// SecuritySection lets owners require two-factor authentication for every member.
function SecuritySection({ org }: { org: string }) {
  const [require2fa, setRequire2fa] = useState<boolean | null>(null);
  const [spike, setSpike] = useState<{ on: boolean; hasQuota: boolean } | null>(null);
  const [teamAccess, setTeamAccess] = useState(false);
  const [scim, setScim] = useState(false);
  const [scimToken, setScimToken] = useState<{ token: string; url: string } | null>(null);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState("");
  useEffect(() => {
    api.orgSecurity(org).then((s) => { setRequire2fa(s.require2fa); setSpike({ on: s.spikeProtection, hasQuota: s.hasQuota }); setTeamAccess(s.teamProjectAccess); setScim(s.scim); })
      .catch((e) => setError(e.message));
  }, [org]);
  const change = async (value: boolean) => {
    setError(""); setSaved("");
    try {
      const s = await api.updateOrgSecurity(org, { require2fa: value });
      setRequire2fa(s.require2fa);
      setSaved(s.require2fa ? "Two-factor authentication is now required." : "Two-factor authentication is no longer required.");
    } catch (e) { setError((e as Error).message); }
  };
  const changeSpike = async (value: boolean) => {
    setError(""); setSaved("");
    try {
      const s = await api.updateOrgSecurity(org, { spikeProtection: value });
      setSpike((x) => x && { ...x, on: s.spikeProtection });
      setSaved(s.spikeProtection ? "Spike protection is on." : "Spike protection is off.");
    } catch (e) { setError((e as Error).message); }
  };
  const changeTeamAccess = async (value: boolean) => {
    setError(""); setSaved("");
    try {
      const s = await api.updateOrgSecurity(org, { teamProjectAccess: value });
      setTeamAccess(s.teamProjectAccess);
      setSaved(s.teamProjectAccess ? "Members and viewers now only see their teams' projects." : "Every member sees every project again.");
    } catch (e) { setError((e as Error).message); }
  };
  if (require2fa === null) return error ? <p className="error">{error}</p> : null;
  return (
    <section className="card">
      <h2>Two-factor authentication</h2>
      <label className="inline">
        <input type="checkbox" checked={require2fa} onChange={(e) => change(e.target.checked)} />
        Require two-factor authentication for every member
      </label>
      <p className="muted small">
        Members without it can't open this organization until they turn it on in Your account. API tokens keep
        working. You need two-factor authentication yourself to turn this on.
      </p>
      <h2>Project access</h2>
      <label className="inline">
        <input type="checkbox" checked={teamAccess} onChange={(e) => changeTeamAccess(e.target.checked)} />
        Members and viewers only see the projects of their teams
      </label>
      <p className="muted small">
        Set up teams under Settings → Teams first. Owners and admins always see every project. The database enforces
        this, so issues, events, traces, replays and every other record of other projects stay hidden too.
      </p>
      <h2>SCIM provisioning</h2>
      <p className="muted small">
        Let your identity provider (Okta, Microsoft Entra ID, OneLogin, …) add and remove members. New people get an
        invitation by email; deactivating someone removes them from the organization. Owners are never removed this way.
      </p>
      {scimToken ? (
        <div className="notice">
          <p className="small">Base URL <code className="mono">{scimToken.url}</code></p>
          <p className="small">Token (shown once) <code className="mono">{scimToken.token}</code></p>
        </div>
      ) : <p className="small">{scim ? "SCIM is on." : "SCIM is off."}</p>}
      <button className="ghost small" onClick={async () => {
        if (scim && !confirm("Make a new SCIM token? The current one stops working.")) return;
        try { setScimToken(await api.rotateScimToken(org)); setScim(true); } catch (e) { setError((e as Error).message); }
      }}>{scim ? "New token" : "Turn on SCIM"}</button>
      {scim && <button className="ghost small" onClick={async () => {
        if (!confirm("Turn SCIM off? Your identity provider can no longer change members.")) return;
        try { await api.disableScim(org); setScim(false); setScimToken(null); } catch (e) { setError((e as Error).message); }
      }}>Turn off</button>}
      {spike?.hasQuota && (
        <>
          <h2>Spike protection</h2>
          <label className="inline">
            <input type="checkbox" checked={spike.on} onChange={(e) => changeSpike(e.target.checked)} />
            Drop sudden floods of errors instead of spending the month's quota in an hour
          </label>
          <p className="muted small">
            When an hour brings far more errors than usual (ten times your normal hourly volume, and at least 2% of the
            monthly quota), further errors that hour are dropped and SDKs are told to wait.
          </p>
        </>
      )}
      {saved && <p className="success">{saved}</p>}
      {error && <p className="error">{error}</p>}
      <h2>Export data</h2>
      <p className="muted small">A ZIP with one JSON-lines file per kind of record: projects, issues, events, transactions, logs, releases, alerts, members and the rest. Secrets and keys are left out.</p>
      <a className="button ghost" href={`/api/0/organizations/${org}/export`} download>Download export</a>
      <DeleteOrg org={org} />
    </section>
  );
}

function DeleteOrg({ org }: { org: string }) {
  const [open, setOpen] = useState(false);
  const [confirmSlug, setConfirmSlug] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  return (
    <>
      <h2>Delete organization</h2>
      <p className="muted small">Closes the organization for everyone at once, stops its SDK keys and removes all its data within minutes. This can't be undone; download an export first if you need the data.</p>
      {!open ? <button className="ghost danger" onClick={() => setOpen(true)}>Delete this organization…</button> : (
        <form onSubmit={async (e) => {
          e.preventDefault(); setError("");
          try { await api.deleteOrg(org, confirmSlug, password); location.href = "/"; } catch (err) { setError((err as Error).message); }
        }}>
          <label>Type <code>{org}</code> to confirm<input required value={confirmSlug} onChange={(e) => setConfirmSlug(e.target.value)} /></label>
          <label>Your password<input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></label>
          <button className="danger-btn" disabled={confirmSlug !== org}>Delete {org} for good</button> <button type="button" className="ghost" onClick={() => setOpen(false)}>Cancel</button>
        </form>
      )}
      {error && <p className="error small">{error}</p>}
    </>
  );
}

const OWNERSHIP_EXAMPLE = `# matcher(s), then owners; the last matching line wins
path:src/billing/*        ann@example.com
url:*/checkout/*          bob@example.com
tags.service:search       ann@example.com`;

const GROUPING_EXAMPLE = `# matcher(s) -> fingerprint; the first matching line wins
type:TimeoutError                  -> timeouts
message:"*connection reset*"       -> network-errors
path:vendor/*                      -> {{ default }}, vendor`;

/** IssueRules edits a project's ownership (auto-assign) and grouping rules. */
function IssueRules({ org, slug }: { org: string; slug: string }) {
  const [rules, setRules] = useState<ProjectRules | null>(null);
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  useEffect(() => { api.projectRules(org, slug).then(setRules).catch((e) => setError(e.message)); }, [org, slug]);
  if (!rules) return error ? <p className="error">{error}</p> : null;

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setMsg(""); setError("");
    try { setRules(await api.saveProjectRules(org, slug, rules)); setMsg("Saved. New events use the rules within 30 seconds."); }
    catch (err) { setError((err as Error).message); }
  };
  return (
    <form className="card form" onSubmit={save}>
      <h2>Ownership rules</h2>
      <p className="muted small">
        Assign new issues automatically. Each line is one or more matchers and the owners&apos; emails; the last line that
        matches wins, and its first owner who is a member gets the issue. Matchers: <code>path:</code>, <code>url:</code>,{" "}
        <code>module:</code>, <code>function:</code>, <code>type:</code>, <code>value:</code>, <code>message:</code>,{" "}
        <code>level:</code>, <code>environment:</code>, <code>release:</code> and <code>tags.name:</code>; <code>*</code> matches anything.
      </p>
      <textarea className="mono rules-input" rows={6} spellCheck={false} aria-label="Ownership rules" placeholder={OWNERSHIP_EXAMPLE}
        value={rules.ownership} onChange={(e) => setRules({ ...rules, ownership: e.target.value })} />

      <h2>Grouping rules</h2>
      <p className="muted small">
        Decide which errors become one issue. Each line is matchers, <code>-&gt;</code>, and a fingerprint: events of the
        first matching line are grouped by it. <code>{"{{ default }}"}</code> stands for the normal grouping. A fingerprint
        the SDK sets itself takes precedence. Applies to new events; existing issues stay as they are.
      </p>
      <textarea className="mono rules-input" rows={6} spellCheck={false} aria-label="Grouping rules" placeholder={GROUPING_EXAMPLE}
        value={rules.grouping} onChange={(e) => setRules({ ...rules, grouping: e.target.value })} />
      <div className="row">
        <button>Save rules</button>
        {msg && <span className="ok-text">{msg}</span>}
        {error && <span className="error">{error}</span>}
      </div>
    </form>
  );
}

/** Repositories (organization-wide) and this project's code mappings: links from stack frames to source files. */
function SourceCode({ org, slug }: { org: string; slug: string }) {
  const [repos, setRepos] = useState<Repository[]>([]);
  const [maps, setMaps] = useState<CodeMapping[]>([]);
  const [repoUrl, setRepoUrl] = useState("");
  const [m, setM] = useState({ repositoryId: "", stackRoot: "", sourceRoot: "", branch: "main" });
  const [error, setError] = useState("");
  const load = useCallback(() => {
    api.repositories(org).then(setRepos).catch((e) => setError(e.message));
    api.codeMappings(org, slug).then(setMaps).catch((e) => setError(e.message));
  }, [org, slug]);
  useEffect(load, [load]);
  const run = async (f: () => Promise<unknown>) => { setError(""); try { await f(); load(); } catch (e) { setError((e as Error).message); } };
  return (
    <section className="card">
      <h2>Source code</h2>
      <p className="muted small">
        Link stack frames to files in your repository, and see suspect commits on issues. Send each release&apos;s commits from CI with{" "}
        <code>errorlens releases set-commits</code>; a commit message with <code>Fixes EL-123</code> resolves issue 123.
      </p>
      <h3>Repositories</h3>
      <ul className="rows">
        {repos.map((r) => (
          <li key={r.id} className="row-item wrap">
            <strong className="mono">{r.name}</strong>
            <span className="muted small grow">{r.url || "no URL: links need one"} · {r.provider}</span>
            {!r.url && <button className="ghost small" onClick={() => {
              const u = prompt(`https:// URL of ${r.name}`, "https://github.com/" + r.name);
              if (u) run(() => api.saveRepository(org, { name: r.name, url: u }, r.id));
            }}>Add URL</button>}
            <button className="ghost small" onClick={() => confirm(`Remove ${r.name}? Its code mappings go too; commits stay.`) && run(() => api.deleteRepository(org, r.id))}>Remove</button>
          </li>
        ))}
      </ul>
      <form className="repo-form" onSubmit={(e) => { e.preventDefault(); run(async () => { await api.saveRepository(org, { name: "", url: repoUrl }); setRepoUrl(""); }); }}>
        <input aria-label="Repository URL" placeholder="https://github.com/acme/web" value={repoUrl} onChange={(e) => setRepoUrl(e.target.value)} />
        <button className="ghost" disabled={!repoUrl}>Add repository</button>
      </form>
      <h3>Code mappings for this project</h3>
      <ul className="rows">
        {maps.map((x) => (
          <li key={x.id} className="row-item wrap">
            <span className="mono grow">{x.stackRoot || "(any path)"} → {x.repository}/{x.sourceRoot} <span className="muted">@{x.branch}</span></span>
            <button className="ghost small" onClick={() => run(() => api.deleteCodeMapping(org, x.id))}>Remove</button>
          </li>
        ))}
      </ul>
      {repos.length > 0 && (
        <form className="repo-form" onSubmit={(e) => { e.preventDefault(); run(async () => { await api.saveCodeMapping(org, { project: slug, ...m }); setM({ ...m, stackRoot: "", sourceRoot: "" }); }); }}>
          <label>Repository
            <select value={m.repositoryId} onChange={(e) => setM({ ...m, repositoryId: e.target.value })}>
              <option value="">Choose…</option>
              {repos.map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}
            </select>
          </label>
          <label>Stack trace root<input className="mono" placeholder="/app/" value={m.stackRoot} onChange={(e) => setM({ ...m, stackRoot: e.target.value })} /></label>
          <label>Source root<input className="mono" placeholder="src/" value={m.sourceRoot} onChange={(e) => setM({ ...m, sourceRoot: e.target.value })} /></label>
          <label>Branch<input className="mono" value={m.branch} onChange={(e) => setM({ ...m, branch: e.target.value })} /></label>
          <button className="ghost" disabled={!m.repositoryId}>Add mapping</button>
        </form>
      )}
      {error && <p className="error">{error}</p>}
    </section>
  );
}

/** Data forwarding: copies of every new error event, after scrubbing, to the team's own systems. */
function Forwarding({ org, slug }: { org: string; slug: string }) {
  const [list, setList] = useState<Forwarder[]>([]);
  const [kind, setKind] = useState("webhook");
  const [cfg, setCfg] = useState<Forwarder["config"]>({});
  const [secret, setSecret] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  const load = useCallback(() => { api.forwarders(org, slug).then(setList).catch((e) => setError(e.message)); }, [org, slug]);
  useEffect(load, [load]);
  const run = async (f: () => Promise<unknown>, ok = "") => { setError(""); setMsg(""); try { await f(); setMsg(ok); load(); } catch (e) { setError((e as Error).message); } };
  const field = (k: keyof Forwarder["config"], label: string, ph: string, required = false) => (
    <label>{label}<input className="mono" required={required} placeholder={ph} value={cfg[k] ?? ""} onChange={(e) => setCfg({ ...cfg, [k]: e.target.value })} /></label>
  );
  return (
    <section className="card">
      <h2>Data forwarding</h2>
      <p className="muted small">Send a copy of every new error event, after scrubbing, to your own webhook, Splunk or an S3-compatible bucket. Up to five per project.</p>
      <ul className="rows">
        {list.map((f) => (
          <li key={f.id} className="row-item wrap">
            <span className="badge">{f.kind}</span>
            <span className="mono small grow">{f.config.url || `s3://${f.config.bucket}/${f.config.prefix ?? ""}`}{f.config.index ? ` (index ${f.config.index})` : ""}</span>
            <span className="muted small">{f.lastError ? <span className="error">{f.lastError}</span> : f.lastSentAt ? <>last sent <TimeAgo iso={f.lastSentAt} /></> : "nothing sent yet"}</span>
            <button className="ghost small" onClick={() => run(() => api.testForwarder(org, slug, f.id), "Test event delivered.")}>Send test</button>
            <button className="ghost small" onClick={() => confirm("Stop forwarding to this destination?") && run(() => api.deleteForwarder(org, slug, f.id))}>Remove</button>
          </li>
        ))}
      </ul>
      <form className="explore-builder" onSubmit={(e) => { e.preventDefault(); run(async () => { await api.createForwarder(org, slug, { kind, config: cfg, secret }); setCfg({}); setSecret(""); }); }}>
        <label>Destination
          <select value={kind} onChange={(e) => { setKind(e.target.value); setCfg({}); }}>
            <option value="webhook">Webhook</option><option value="splunk">Splunk (HTTP Event Collector)</option><option value="s3">Amazon S3 or compatible</option>
          </select>
        </label>
        {kind === "webhook" && field("url", "URL", "https://example.com/errorlens-events", true)}
        {kind === "splunk" && field("url", "HEC URL", "https://splunk.example.com:8088", true)}
        {kind === "splunk" && field("index", "Index", "optional")}
        {kind === "s3" && field("bucket", "Bucket", "my-error-archive", true)}
        {kind === "s3" && field("region", "Region", "us-east-1")}
        {kind === "s3" && field("prefix", "Key prefix", "errorlens/")}
        {kind === "s3" && field("endpoint", "Endpoint", "only for S3-compatible storage")}
        {kind === "s3" && field("accessKeyId", "Access key ID", "", true)}
        <label>{kind === "webhook" ? "Signing secret (optional)" : kind === "splunk" ? "HEC token" : "Secret access key"}
          <input type="password" autoComplete="off" required={kind !== "webhook"} value={secret} onChange={(e) => setSecret(e.target.value)} />
        </label>
        <button>Add</button>
      </form>
      {msg && <p className="ok-text small">{msg}</p>}
      {error && <p className="error small">{error}</p>}
    </section>
  );
}

/** Teams: groups of members and the projects they work on. */
function TeamsSection({ org, isAdmin }: { org: string; isAdmin: boolean }) {
  const [teams, setTeams] = useState<Team[]>([]);
  const [members, setMembers] = useState<{ id: string; email: string }[]>([]);
  const [projects, setProjects] = useState<string[]>([]);
  const [edit, setEdit] = useState<{ id: string | null; name: string; members: string[]; projects: string[] } | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.teams(org).then(setTeams).catch((e) => setError(e.message)); }, [org]);
  useEffect(() => {
    load();
    if (isAdmin) {
      api.members(org).then((m) => setMembers(m.members.map((x) => ({ id: x.userId, email: x.email })))).catch(() => {});
      api.projects(org).then((p) => setProjects(p.map((x) => x.slug))).catch(() => {});
    }
  }, [load, org, isAdmin]);
  const toggle = (list: string[], v: string) => list.includes(v) ? list.filter((x) => x !== v) : [...list, v];
  const save = async () => {
    if (!edit) return;
    setError("");
    try { await api.saveTeam(org, edit.id, { name: edit.name, members: edit.members, projects: edit.projects }); setEdit(null); load(); }
    catch (e) { setError((e as Error).message); }
  };
  return (
    <section className="card">
      <h2>Teams</h2>
      <p className="muted small">Group members by what they work on. With project access limited to teams (Settings → Security), members and viewers only see their teams' projects.</p>
      <ul className="rows">
        {teams.map((t) => (
          <li key={t.id} className="row-item wrap">
            <strong>{t.name}</strong>
            <span className="muted small grow">{t.members.length} member{t.members.length === 1 ? "" : "s"} · {t.projects.length ? t.projects.join(", ") : "no projects"}</span>
            {isAdmin && <button className="ghost small" onClick={() => setEdit({ id: t.id, name: t.name, members: t.members.map((m) => m.id), projects: t.projects })}>Edit</button>}
            {isAdmin && <button className="ghost small" onClick={() => confirm(`Delete the team ${t.name}?`) && api.deleteTeam(org, t.id).then(load).catch((e) => setError(e.message))}>Delete</button>}
          </li>
        ))}
        {teams.length === 0 && <li className="muted small">No teams yet.</li>}
      </ul>
      {isAdmin && !edit && <button onClick={() => setEdit({ id: null, name: "", members: [], projects: [] })}>New team</button>}
      {edit && (
        <form onSubmit={(e) => { e.preventDefault(); save(); }}>
          <label>Name<input required maxLength={64} value={edit.name} onChange={(e) => setEdit({ ...edit, name: e.target.value })} /></label>
          <fieldset><legend>Members</legend>
            {members.map((m) => (
              <label key={m.id} className="inline"><input type="checkbox" checked={edit.members.includes(m.id)} onChange={() => setEdit({ ...edit, members: toggle(edit.members, m.id) })} />{m.email}</label>
            ))}
          </fieldset>
          <fieldset><legend>Projects</legend>
            {projects.map((p) => (
              <label key={p} className="inline"><input type="checkbox" checked={edit.projects.includes(p)} onChange={() => setEdit({ ...edit, projects: toggle(edit.projects, p) })} />{p}</label>
            ))}
          </fieldset>
          <button>Save team</button> <button type="button" className="ghost" onClick={() => setEdit(null)}>Cancel</button>
        </form>
      )}
      {error && <p className="error small">{error}</p>}
    </section>
  );
}
