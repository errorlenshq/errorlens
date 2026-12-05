---
title: Encryption
description: Encrypt every stored ErrorLens event with AES-256-GCM using your own key: how to enable it, rotate keys, back them up and what stays searchable.
section: Privacy & security
order: 2
seo_title: Encryption of Stored Events
---

## In transit

All traffic to ErrorLens uses HTTPS. On errorlens.io, connections are encrypted from your SDK or browser to Cloudflare's edge, and again from Cloudflare to the ErrorLens servers, with certificates verified at each hop.

## At rest

ErrorLens can encrypt the full payload of every stored event — stack traces, variables, request data, breadcrumbs — with **AES-256-GCM**:

- Each organization has its own data key. Data keys are themselves encrypted with a master key that is kept outside the database.
- Each event is bound to its own ID, so an encrypted payload can't be copied onto another event.
- [Attachments](/docs/attachments/) and [session replay](/docs/session-replay/) recordings are encrypted the same way.
- Someone who obtains a database backup without the master key can see issue titles and counts, but not the contents of events.

**On errorlens.io, encryption at rest is always on.**

## Self-hosted

Set a 32-byte key, base64-encoded, to turn encryption on:

```bash
openssl rand -base64 32
```

```bash
ERRORLENS_ENCRYPTION_KEY="<the generated key>"
```

Events received afterwards are encrypted; existing events stay readable as they are.

> **Back up the key.** It is the only way to read encrypted events. If it is lost, they cannot be recovered — by you or by anyone else.

Issue titles, culprits, tags and counts stay unencrypted so you can still search, sort and filter issues.

## Rotating the key

Rotate the master key if it might have leaked, or on a schedule. The events themselves aren't re-encrypted; only each organization's small data key gets a new wrapping, so this takes seconds and causes no downtime.

1. Back up the database and the current key.
2. Generate a new key, set it as `ERRORLENS_ENCRYPTION_KEY`, set the old one as `ERRORLENS_ENCRYPTION_KEY_PREVIOUS`, and restart. Everything stays readable. Each organization's key moves to the new master key the first time it's used.
3. Move the rest at once and check each one:

   ```bash
   docker compose -f deploy/docker-compose.yml exec errorlens errorlens rotate-encryption-key
   ```

   If any key can't be opened with either master key, nothing is changed and you're told which organization failed.
4. Remove `ERRORLENS_ENCRYPTION_KEY_PREVIOUS` and restart. Keep the old key with your older backups: a backup taken before the rotation still needs it.
