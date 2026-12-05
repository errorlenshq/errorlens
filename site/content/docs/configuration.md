---
title: Configuration reference
description: Every ErrorLens server setting: database, public URL, email, SSO, encryption, metrics, hosted mode and billing, configured with environment variables or errorlens.yaml.
section: Self-hosting
order: 2
seo_title: Server Configuration Reference
---

ErrorLens is configured with environment variables. With Docker Compose, put them in `deploy/.env`.

You can also use a YAML file: `/etc/errorlens/errorlens.yaml`, or the path in `ERRORLENS_CONFIG`. It uses the same names in lowercase without the `ERRORLENS_` prefix. Lists become comma-separated values, and environment variables win over the file. Unknown names stop the server, so typos don't go unnoticed. Keep the file private (`chmod 600`), because it holds secrets.

```yaml
# /etc/errorlens/errorlens.yaml
database_url: postgres://errorlens:…@db:5432/errorlens
public_url: https://errors.example.com
trusted_proxies: [10.0.0.0/8]
email_provider: resend
email_api_key: re_…
email_from: ErrorLens <alerts@example.com>
metrics_addr: 127.0.0.1:9090
```

## Core

| Variable | Default | Description |
|---|---|---|
| `ERRORLENS_DATABASE_URL` | *(required)* | PostgreSQL connection URL, e.g. `postgres://user:pass@db:5432/errorlens?sslmode=require` |
| `ERRORLENS_PUBLIC_URL` | `http://localhost:8080` | The address people and SDKs use. Appears in DSNs and email links. Use `https://` in production — it also turns on secure cookies |
| `ERRORLENS_LISTEN_ADDR` | `:8080` | Address and port to listen on |
| `ERRORLENS_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `ERRORLENS_WORKERS` | `16` | Background jobs (event processing, alerts) run at once. Raise it on bigger servers; each uses a database connection |
| `ERRORLENS_SESSION_TTL` | `336h` | How long a sign-in lasts (14 days) |
| `ERRORLENS_TRUSTED_PROXIES` | | Comma-separated IPs or CIDR ranges of reverse proxies whose `X-Forwarded-For` header is believed |
| `ERRORLENS_METRICS_ADDR` | *(off)* | Serve Prometheus metrics at `http://<addr>/metrics` on a listener of its own, e.g. `127.0.0.1:9090` |
| `ERRORLENS_CONFIG` | `/etc/errorlens/errorlens.yaml` | Optional configuration file (see above) |

## Privacy and security

| Variable | Default | Description |
|---|---|---|
| `ERRORLENS_ENCRYPTION_KEY` | | Base64-encoded 32-byte key that turns on [encryption of stored events](/docs/encryption/). Generate with `openssl rand -base64 32` and back it up |
| `ERRORLENS_ALLOW_PRIVATE_WEBHOOKS` | `false` | Let alert webhooks and uptime checks reach private and loopback addresses. Keep it off on servers shared by several teams |

## Email

See [Email](/docs/email/) for a ready-to-copy setup per provider and how to send a test email.

| Variable | Default | Description |
|---|---|---|
| `ERRORLENS_EMAIL_PROVIDER` | *(off)* | `smtp`, `sendgrid`, `resend`, `ses`, `postmark`, `mailgun` or `brevo`. Without email, invitation links are shown in the dashboard and password resets need an administrator. Setting only `ERRORLENS_SMTP_HOST` selects `smtp` |
| `ERRORLENS_EMAIL_FROM` | | Sender, e.g. `ErrorLens <alerts@example.com>`, verified with your provider. `ERRORLENS_SMTP_FROM` also works |
| `ERRORLENS_EMAIL_API_KEY` | | API key for SendGrid, Resend, Mailgun or Brevo; the server token for Postmark |
| `ERRORLENS_SMTP_HOST` | | SMTP server |
| `ERRORLENS_SMTP_PORT` | `587` | 465 = TLS from the start; other ports upgrade with STARTTLS. The password is only sent encrypted |
| `ERRORLENS_SMTP_USERNAME` | | SMTP user |
| `ERRORLENS_SMTP_PASSWORD` | | SMTP password |
| `ERRORLENS_MAILGUN_DOMAIN` | | Mailgun sending domain, e.g. `mg.example.com` |
| `ERRORLENS_MAILGUN_REGION` | `us` | `us` or `eu` |
| `ERRORLENS_SES_REGION` | | Amazon SES region (or `AWS_REGION`) |
| `ERRORLENS_SES_ACCESS_KEY_ID` | | Access key with `ses:SendEmail` (or `AWS_ACCESS_KEY_ID`) |
| `ERRORLENS_SES_SECRET_ACCESS_KEY` | | Its secret (or `AWS_SECRET_ACCESS_KEY`; `AWS_SESSION_TOKEN` is used when set) |

## Single sign-on (OpenID Connect)

| Variable | Description |
|---|---|
| `ERRORLENS_OIDC_ISSUER` | Your provider's issuer URL, e.g. `https://accounts.google.com` |
| `ERRORLENS_OIDC_CLIENT_ID` | Client ID of the app you registered with the provider |
| `ERRORLENS_OIDC_CLIENT_SECRET` | Its client secret |
| `ERRORLENS_OIDC_NAME` | Button label on the sign-in page, e.g. `Google` |
| `ERRORLENS_OIDC_AUTO_JOIN_ORG` | Organization slug that new SSO users join automatically |
| `ERRORLENS_OIDC_DEFAULT_ROLE` | Role they get there, e.g. `member` |
| `ERRORLENS_OIDC_ALLOWED_DOMAINS` | Comma-separated email domains allowed to auto-join, e.g. `example.com` |

Register `<ERRORLENS_PUBLIC_URL>/api/0/auth/oidc/callback` as the redirect URL with your provider.

## Single sign-on (SAML 2.0)

Use SAML instead when your identity provider prefers it (Okta, Microsoft Entra ID, Google Workspace, OneLogin, ADFS, Keycloak). When both are set, OpenID Connect is used.

| Variable | Description |
|---|---|
| `ERRORLENS_SAML_IDP_METADATA_URL` | Your identity provider's metadata URL (https) |
| `ERRORLENS_SAML_IDP_METADATA_FILE` | Or a file holding that metadata |
| `ERRORLENS_SAML_NAME` | Button label on the sign-in page, e.g. `Okta` |
| `ERRORLENS_SAML_AUTO_JOIN_ORG` | Organization slug that new SSO users join automatically |
| `ERRORLENS_SAML_DEFAULT_ROLE` | Role they get there, e.g. `member` |
| `ERRORLENS_SAML_ALLOWED_DOMAINS` | Comma-separated email domains allowed to auto-join |
| `ERRORLENS_SAML_SP_CERT_FILE`, `ERRORLENS_SAML_SP_KEY_FILE` | Optional certificate and key, to sign requests and accept encrypted assertions |

In your identity provider, create a SAML app with:

- **ACS (reply) URL:** `<ERRORLENS_PUBLIC_URL>/auth/saml/acs`
- **Entity ID (audience):** `<ERRORLENS_PUBLIC_URL>/auth/saml/metadata` (that URL also serves the full service-provider metadata)
- An `email` attribute (or an email-address NameID).

Assertions must be signed by the identity provider. Only sign-ins started from the ErrorLens sign-in page are accepted; unsolicited (IdP-initiated) responses are refused because they can be replayed. The identity provider's metadata is refreshed daily, so certificate rotations are picked up.

## SCIM provisioning

Each organization's owner can turn on SCIM under **Settings → Security** and give the base URL and token to the identity provider. It can then create, update, deactivate and delete users (`/scim/v2/Users`). New people are invited by email (they accept, then sign in with SSO); deactivating or deleting someone removes their membership and pending invitations. Owners are never removed through SCIM. Groups are not synced; use [teams](/docs/members-roles/) for project access.

## Hosted mode

For running ErrorLens as a service for other people. See [Hosted mode](/docs/hosted-mode/).

| Variable | Default | Description |
|---|---|---|
| `ERRORLENS_SIGNUP_ENABLED` | `false` | Let anyone create an account and organization |
| `ERRORLENS_FREE_EVENT_QUOTA` | `5000` | Monthly error events for organizations created by sign-up |
| `ERRORLENS_TENANT_DOMAIN` | | Serve each organization at `<org>.<domain>` |
| `ERRORLENS_STRIPE_SECRET_KEY` | | Stripe API key for paid plans |
| `ERRORLENS_STRIPE_WEBHOOK_SECRET` | | Signing secret of the Stripe webhook pointed at `/webhooks/stripe` |
| `ERRORLENS_STRIPE_PLANS` | | Plans as `id:price_id:monthly_events`, comma-separated |

## Commands

| Command | Purpose |
|---|---|
| `errorlens serve [--role=all\|web\|worker] [--no-migrate]` | Run the server |
| `errorlens migrate` | Apply database migrations and exit |
| `errorlens sourcemaps upload …` | Upload source maps — see [Releases and source maps](/docs/releases-source-maps/) |
| `errorlens demo --dsn … [--platform python\|javascript]` | Send sample data |
| `errorlens email-test --to you@example.com` | Send a test email with the configured provider |
| `errorlens version` | Print the version |
