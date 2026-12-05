---
title: Account security
description: Protect ErrorLens accounts with two-factor authentication, OpenID Connect single sign-on, session controls, API tokens and the audit log.
section: Privacy & security
order: 3
seo_title: Account Security: 2FA and SSO
---

## Passwords

Passwords must be at least 10 characters and are stored as Argon2id hashes — never in readable form. Repeated failed sign-ins are slowed down per IP address and per account. Change your password under **Account → Password**; if you forget it, use **Forgot password?** on the sign-in page to get a reset link by email.

## Two-factor authentication

Two-factor authentication (2FA) asks for a 6-digit code from an authenticator app after your password, so a stolen password alone isn't enough.

![The account page](/screenshots/account.webp "Password, two-factor authentication and your organizations")

1. Open **Account** (your email address at the top right) and click **Set up two-factor authentication**.
2. Add the account to an authenticator app — 1Password, Google Authenticator, Authy and others all work — with the link or setup key shown.
3. Enter the 6-digit code the app shows to confirm.
4. **Save the 10 recovery codes** somewhere safe. Each one works once, in place of a code, if you lose your phone.

You can turn 2FA off again from the same page; it asks for a current code first.

### Require 2FA for an organization

Owners can require two-factor authentication for everyone under **Settings → Security**. Members without it can't open the organization until they turn it on in **Your account**, and they're told why. API tokens keep working. You need 2FA yourself before you can require it, so you can't lock yourself out.

## Single sign-on

Self-hosted servers can let people sign in with any OpenID Connect provider — Google Workspace, Microsoft Entra ID, Okta, Keycloak, Authentik and others — and can add people from allowed email domains to an organization automatically on their first sign-in. SAML 2.0 works too, and each organization can let its identity provider add and remove members with SCIM. See the `ERRORLENS_OIDC_*` and `ERRORLENS_SAML_*` settings in [Configuration](/docs/configuration/).

## Sessions

A sign-in lasts 14 days. **Sign out** ends the session on all your organization subdomains at once.

**Your account → Where you're signed in** lists your sessions: device, address and last activity. You can sign out any one of them, or all of them except the current one.

- Changing your password, or turning 2FA on or off, signs out every other session.
- Resetting your password through **Forgot password?** signs you out everywhere.
- When your account is signed in from a browser or network it hasn't used before, you get an email with the device and address. If it wasn't you, change your password and sign out the other sessions.

## API tokens

API tokens let scripts and CI use the ErrorLens API, for example to [upload source maps](/docs/releases-source-maps/). Admins and owners create them under **Settings → API tokens**. Pick what the token is for, and it can do only that:

| Purpose | Can |
|---|---|
| Upload source maps (CI) | upload release files, nothing else |
| Read only | read issues, events, logs, traces and settings |
| Triage issues | read, and resolve or ignore issues |
| Full access (admin) | everything an admin can |

Tokens also have limits beyond their purpose:

- **Expiry.** Tokens expire after 30 days, 90 days (the default) or a year, unless you choose "never".
- **The creator's access.** A token never has more rights than the person who created it has *now*. It stops working when that person leaves the organization.
- **Organization data only.** Tokens can't reach account settings: password, two-factor, sessions or invitations.

The token is shown once, starts with `el_`, and is stored only as a hash. Revoke it to stop it immediately. Over the API, `POST /api/0/organizations/{org}/tokens` takes `scopes` (`read`, `issues:write`, `releases:write`, `admin`) and `expiresInDays`.

Send it as a bearer token:

```bash
curl -H "Authorization: Bearer el_…" https://errorlens.io/api/0/organizations/acme-shop/projects
```

![API tokens](/screenshots/settings-tokens.webp "Tokens with their role, creator and last use")

## Audit log

**Settings → Audit log** (admins and owners) records security-relevant activity in the organization, with who did it, when and from which IP address:

- every time someone **opens an event**
- sign-ins, failed sign-ins and sign-outs
- 2FA and password changes
- members invited, joining, changing role or leaving
- projects, client keys, API tokens, alert destinations, alert rules and monitors created
- projects, client keys, API tokens and alert destinations changed or deleted
- issue status changes

The audit log can't be edited or deleted, by anyone in the organization or by the application itself.

![The audit log](/screenshots/settings-audit.webp "Who did what, and when")

## Exporting and deleting data

An organization's owner can download everything under **Settings → Security → Export data**: a ZIP with one JSON-lines file per kind of record (projects, issues, events, transactions, logs, releases, alerts, members, …). Secrets, keys and password hashes are never included.

**Delete organization** (owner, with your password and the organization's slug typed out) closes it for everyone at once: members lose access, SDK keys stop accepting events within 30 seconds, and every record is removed in the background a few minutes later. An organization with a running subscription has to cancel it first. The audit entry of the deletion is kept.

Anyone can close their own account under **Your account → Close account**. If you're the only owner of an organization, make someone else an owner or delete the organization first, so nobody else's data is left without an owner.

## Reporting a vulnerability

Please email **security@errorlens.io** with details. Don't open a public GitHub issue for security problems. We acknowledge reports within three business days.
