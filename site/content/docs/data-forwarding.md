---
title: Data forwarding
description: Send a scrubbed copy of every new error event to your own webhook, Splunk HTTP Event Collector or S3-compatible bucket.
section: Features
order: 6.6
seo_title: Forward Error Events to Webhooks, Splunk and S3
---

Keep your own copy of error events, or feed them to a SIEM. Under **Settings → Projects → (project) → Data forwarding**, an admin adds up to five destinations per project:

| Destination | Needs | What is sent |
|---|---|---|
| **Webhook** | an `https://` URL; optional signing secret | `POST` JSON `{"action": "event.created", "organization", "project", "issue_id", "event"}`, signed like [alert webhooks](/docs/alerts/) in `X-ErrorLens-Signature` when a secret is set |
| **Splunk** | the HTTP Event Collector URL and token; optional index | one HEC event per error, `sourcetype` `errorlens:event`, `source` `errorlens:<project>` |
| **S3** | bucket, region, access key ID and secret access key; optional key prefix; an endpoint for S3-compatible storage (MinIO, R2, …) | one JSON object per event at `<prefix>/<project>/<yyyy>/<mm>/<dd>/<event id>.json` |

Events are forwarded after [data scrubbing](/docs/data-scrubbing/), exactly as stored. Failed deliveries are retried; the last error shows next to the destination, and **Send test** sends a sample event at once. Secrets are encrypted with the organization's key when [encryption](/docs/encryption/) is on, and addresses on private networks are refused like webhooks are.

For S3, the key needs only `s3:PutObject` on the bucket (or the prefix).
