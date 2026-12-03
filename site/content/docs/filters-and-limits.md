---
title: Filters, rate limits and spike protection
description: Drop noise before it's stored (browser extensions, localhost, crawlers, message and release patterns), limit each DSN key, and stop a sudden flood of errors from using up your quota.
section: Features
order: 9
seo_title: Inbound Filters, Rate Limits and Spike Protection
---

Three controls decide what ErrorLens keeps when errors arrive. Each one runs before anything is stored.

## Inbound filters

**Project settings → Inbound filters.** Error events that match are dropped when they arrive. They aren't stored, don't count against your quota, and show up as *filtered* in usage. The SDK still gets a success reply, so it doesn't send them again.

| Filter | Drops |
|---|---|
| Errors caused by browser extensions | errors whose stack frames come from `chrome-extension://`, `moz-extension://`, `safari-extension://` and similar, plus well-known messages injected by extensions and toolbars |
| Events from localhost | errors from pages on `localhost`, `*.localhost`, `127.0.0.1` or `::1`, or reported by a user on a loopback address |
| Web crawlers and bots | requests from search engines, SEO tools, archivers, AI crawlers and uptime monitors, matched by name, so real phones such as "CUBOT" aren't caught |
| Error messages | messages matching your patterns, one per line |
| Releases | events from releases matching your patterns, e.g. `*-dev` or `staging@*` |

In patterns, `*` matches anything and everything else is literal. Matching is case-insensitive and covers the whole text: `*ResizeObserver*` matches any message containing ResizeObserver. A message is checked both as `Type: value` and as the value alone. You can have up to 100 patterns of up to 200 characters each.

Changes apply to new events within seconds.

## Rate limit per DSN key

**Project settings → Client keys.** Click the key's limit to set how many events it may send per minute, hour or day. When it's reached, ErrorLens answers `429 Too Many Requests` with `Retry-After`. The SDKs pause sending and drop events until then. Use separate keys to throttle a noisy service or environment without affecting the others.

Every project also has a fixed server-wide limit: bursts of up to 1,000 events, refilling at 100 per second.

## Spike protection

**Settings → Security → Spike protection** (owners), on by default for organizations with a monthly quota. When one hour brings far more errors than usual, the rest of that hour's errors are dropped, so a bug firing in a loop can't spend the whole month's quota at once. The SDKs are told to wait until the hour ends.

The hourly limit is the largest of:

- ten times the organization's average hourly volume over the last seven days;
- 2% of the monthly quota;
- 50 events.

Dropped events count as *dropped* in usage, not *accepted*. On a server with several ErrorLens processes, each process counts its own share, so the limit is approximate. Organizations without a quota, the default on self-hosted servers, aren't affected.

## Over the API

```bash
# inbound filters (part of the project settings)
curl -X PUT -H "Authorization: Bearer el_…" -H "Content-Type: application/json" \
  https://errors.example.com/api/0/organizations/acme/projects/web/ \
  -d '{"name":"Web","platform":"javascript","retentionDays":90,"scrubDefaults":true,"scrubIp":"truncate",
       "sensitiveFields":[],"safeFields":[],
       "filters":{"browserExtensions":true,"localhost":true,"webCrawlers":true,
                  "errorMessages":["*ResizeObserver*"],"releases":["*-dev"]}}'

# 1,000 events per minute for one key (null removes the limit)
curl -X PUT -H "Authorization: Bearer el_…" -H "Content-Type: application/json" \
  https://errors.example.com/api/0/organizations/acme/projects/web/keys/<key-id> \
  -d '{"rateLimit":{"count":1000,"window":60}}'
```
