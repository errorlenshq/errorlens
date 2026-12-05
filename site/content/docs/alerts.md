---
title: Alerts
description: Configure ErrorLens alerts for new issues, regressions, spikes and monitors, delivered to email, Slack, Discord or signed webhooks with cooldowns.
section: Features
order: 7
seo_title: Alerts: Email, Slack, Discord, Webhooks
---

Alerts have two parts: **destinations** say *where* notifications go, and **rules** say *when* to send them. The **Alerts** page manages both, and lists every notification that was sent. Admins and owners can change alerts.

![The alerts page](/screenshots/alerts.webp "Destinations, rules and recent notifications")

## Destinations

Click **Add destination** and pick a type:

| Type | What to enter |
|---|---|
| **Slack** | An [incoming webhook URL](https://api.slack.com/messaging/webhooks) for the channel to post in |
| **Discord** | A channel webhook URL (Channel settings → Integrations → Webhooks) |
| **Email** | One or more addresses, separated by commas |
| **Webhook** | Any HTTPS URL, and optionally a signing secret |

Use **Send test** to check a destination before relying on it. Webhook URLs are hidden after saving, because they work like passwords.

## Rules

A rule fires when its condition is met for an issue that matches its filters:

| When | Fires |
|---|---|
| **A new issue is created** | The first time an error is seen |
| **A resolved issue happens again** | When a [regression](/docs/issues/#regressions) reopens a resolved issue |
| **An issue spikes** | When an issue gets at least *N* events within *M* minutes, e.g. 50 in 5 minutes |

Narrow a rule with:

- **Project** — one project, or all projects
- **Minimum level** — e.g. *error and above* to skip warnings
- **Environment** — e.g. `production`; leave empty for any

Then tick the destinations to send to and click **Add rule**. Untick **Enabled** to pause a rule without deleting it. New and changed rules take effect within 15 seconds.

### Avoiding noise

- A rule notifies about the same issue at most **once an hour**, however many events arrive. Regression alerts are always sent.
- Issues you have **ignored** never trigger alerts.
- Monitor alerts ([uptime](/docs/uptime-monitors/) and [cron](/docs/cron-monitors/)) are sent only when a monitor's status changes.

## What a notification contains

Every notification names the reason (*New issue*, *Regression*, *Spike: 50+ events in 5 min*), the project, the issue title and culprit, its level and event count, and a link straight to the issue in your dashboard.

## Webhooks

Webhooks receive a JSON `POST`:

```json
{
  "event": "issue.alert",
  "data": {
    "subject": "[checkout-api] New issue: ZeroDivisionError: division by zero",
    "reason": "New issue",
    "title": "ZeroDivisionError: division by zero",
    "culprit": "shop.pricing in average_price",
    "project": "checkout-api",
    "organization": "acme-shop",
    "level": "error",
    "url": "https://acme-shop.errorlens.io/issues/42",
    "issueId": 42,
    "count": 1,
    "firedAt": "2026-11-26T09:41:12Z",
    "rule": "New issues in production"
  }
}
```

### Verifying the signature

If you set a signing secret, each request carries an `X-ErrorLens-Signature` header: `sha256=` followed by the hex HMAC-SHA256 of the raw request body, keyed with your secret. Compute the same value and compare before trusting the request:

```python
import hashlib, hmac

def verify(body: bytes, header: str, secret: str) -> bool:
    expected = "sha256=" + hmac.new(secret.encode(), body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, header)
```

```js
import { createHmac, timingSafeEqual } from "node:crypto";

function verify(body, header, secret) {
  const expected = "sha256=" + createHmac("sha256", secret).update(body).digest("hex");
  return header.length === expected.length && timingSafeEqual(Buffer.from(header), Buffer.from(expected));
}
```

Failed deliveries are retried automatically. On the hosted service, webhooks can only reach public internet addresses.

## Email

Email alerts come from `alerts@errorlens.io`. Add it to your contacts so they don't land in spam.

## Metric alerts

Issue rules fire on single issues. **Metric alerts** watch a number instead, checked every minute (every five for windows over an hour):

- anything from [Explore](/docs/explore-and-dashboards/): error counts, users affected, transaction p95 or failure rate, span durations, log counts, with a project filter;
- a [custom metric](/docs/metrics/), with any aggregate (sum, average, p95, last value, …);
- the crash-free session rate from [release health](/docs/release-health/), per project and environment.

Pick the window (5 minutes to a day), **above** or **below**, an optional warning threshold and a critical one. You are notified when the state changes (ok → warning → critical) and again when it recovers. When there is nothing to measure (no transactions for a percentile, no sessions for a crash-free rate) the alert keeps its state instead of firing.

## More destinations

Besides email, Slack, Discord and signed webhooks, alerts can go to:

- **Microsoft Teams**: the URL of a Teams workflow ("Post to a channel when a webhook request is received") or an incoming webhook.
- **PagerDuty**: an Events API v2 integration key. Metric alerts and monitors resolve the incident when they recover.
- **Opsgenie**: an API integration key (US or EU region). Recoveries close the alert.
- **Telegram**: a bot token from @BotFather and the chat id of a group or channel the bot was added to.

## Emails about your issues

Besides alert rules, everyone gets an email when an issue is assigned to them, when someone else comments on an issue assigned to them, and when one of their issues comes back after being resolved. Each person turns these on or off under **Your account → Notifications**, per organization. They need [email](/docs/email/) to be configured on the server.
