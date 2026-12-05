---
title: Usage and quotas
description: How ErrorLens counts events, what the free hosted plan includes, what happens at the monthly limit, rate limits, and how to reduce event volume.
section: Team & account
order: 2
seo_title: Usage and Quotas
---

Owners can see their organization's usage under **Settings → Usage & billing**.

![Usage and billing](/screenshots/settings-billing.webp "Events received this month against the monthly quota")

## What counts

| Data | Counts toward the quota |
|---|---|
| Error events (exceptions and messages) | Yes — one each |
| Performance transactions | No |
| Log lines | No — shown in usage only |
| Cron check-ins and uptime checks | No |
| Events dropped by rate limits | No |

Usage resets on the first day of each month (UTC).

## Plans

| Plan | Monthly error events | Price |
|---|---|---|
| Free | 5,000 | $0 |
| Self-hosted | Unlimited | $0 |

Paid plans with higher quotas are coming. If you need more now, email [hello@errorlens.io](mailto:hello@errorlens.io).

## At the limit

When the quota is reached, ErrorLens rejects further error events until the month ends. SDKs receive `429 Too Many Requests` with a one-hour `Retry-After`, so they stop sending instead of retrying constantly. Nothing already stored is affected, and performance data and logs keep arriving.

To make the quota go further:

- Drop noise in the SDK with `before_send` — health checks, expected 404s, bots.
- **Archive** issues you don't intend to fix; archived issues still count, so add an [inbound filter](/docs/filters-and-limits/) or filter their source in the SDK if they are frequent.
- Use a sample rate on very high-volume services: `sample_rate=0.25` (Python) or `sampleRate: 0.25` (JavaScript) sends one error in four.

## Rate limits

Separately from the monthly quota, each DSN key accepts bursts of up to 1,000 events, refilling at 100 per second, to protect the service from runaway loops. See [Other languages](/docs/other-sdks/#rate-limits).

## Stats

**Settings → Stats** shows what happened to everything your SDKs sent over the last 24 hours to 90 days, per category (errors, transactions, logs, sessions, replays, profiles, attachments, metrics, feedback, check-ins) and per project:

- **Accepted**: stored.
- **Filtered**: dropped by inbound filters or project settings (for example replays or attachments turned off).
- **Rate limited**: over a project, DSN key or server limit, or held back by spike protection.
- **Over quota**: the organization's monthly quota was used up.
- **Dropped by SDK**: discarded before sending, by sampling, the SDK's own limits or network errors, as SDKs report it in client reports.
