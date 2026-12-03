---
title: Performance issues
description: ErrorLens finds N+1 queries, slow database queries, consecutive HTTP calls, large responses and render-blocking assets in your traces and opens issues for them.
section: Features
order: 3.1
seo_title: Detect N+1 Queries and Slow Queries Automatically
---

Some of the slowest code never throws an error. ErrorLens reads the spans of every transaction it receives and looks for patterns that waste time. Each pattern it finds becomes an issue next to your errors, marked **Performance**, with the spans that caused it and a link to the trace.

Performance issues work like other [issues](/docs/issues/): they are grouped, counted, assigned, resolved and archived the same way. Search for them with `category:performance`, or leave them out with `!category:performance`.

## What is detected

| Issue | When | What to do |
|---|---|---|
| **N+1 Query** | The same query, with different values, runs 5 or more times one after another in one request, taking 50 ms or more in total | Load the rows in one query: a join, or `WHERE id IN (…)` |
| **Slow DB Query** | A query takes 1 second or longer | Look at its plan (`EXPLAIN`); a missing index is the usual cause |
| **Consecutive HTTP** | 3 or more outgoing HTTP calls of 300 ms or more each run one after another, 2 seconds or more in total | If they don't depend on each other, make them at the same time |
| **Large HTTP payload** | A response is 1 MB or larger | Compress it, paginate it, or send only the fields you need |
| **Render-blocking asset** | On a page whose first paint took 2 seconds or more, a stylesheet or script held it up for 500 ms or more (and at least a third of it) | Load it with `defer` or `async`, inline what's critical, or make it smaller |

Queries are compared with their values taken out, so `WHERE order_id = 7` and `WHERE order_id = 8` count as the same query. Transaction statements (`BEGIN`, `COMMIT`, `SET`, …) are ignored. Queries that run at the same time aren't an N+1, and HTTP calls that run at the same time aren't consecutive.

## How they are grouped

One issue per kind of problem, transaction and query (or URL). An N+1 on `GET /orders` and the same N+1 on `GET /invoices` are two issues, because each needs its own fix. URLs are compared without their query string and with ids replaced, so `/users/12` and `/users/13` are the same call.

A busy endpoint with an N+1 doesn't send an event for every request: each problem is recorded at most once every 10 seconds, enough to count how often it happens and show recent examples.

## The issue page

The issue page shows what is slow (the query, URLs or file), why it matters and how to fix it, the time it took out of the whole transaction, and the spans involved in a timeline. **View trace** opens the full trace with everything else that happened in the request.

Performance issues are created as *warnings* with low priority. Alerts for new issues fire from *error* level by default, so you only get alerted about performance issues if you set an alert rule's minimum level to *warning*. See [Alerts](/docs/alerts/).

## What they need

Performance issues are found in [transactions](/docs/performance/), so tracing must be on in your SDK, and the spans must say what they did:

- **database spans**: op `db` (or `db.*`) with the query as their description. With OpenTelemetry, any span with a `db.statement` or `db.query.text` attribute.
- **HTTP calls**: op `http.client` with the method and URL as their description, like `GET https://api.example.com/users`. With OpenTelemetry, client spans with an `http.request.method` attribute.

ErrorLens' own SDKs record outgoing HTTP calls automatically, but not database queries yet: add a span around them yourself (`with errorlens.start_span("db", query):` in Python), or use OpenTelemetry's instrumentation for your database driver. Many other SDKs that speak the standard envelope protocol record database queries for common drivers.

Large payloads need the response size in the span's data (`http.response_content_length`, `http.decoded_response_content_length` or `http.response_transfer_size`). Render-blocking assets need page-load transactions from the browser with an FCP [web vital](/docs/web-vitals/).

## Turning it off

Detection is on for every project. To turn it off for one, untick **Find slow patterns in traces** under **Settings → Projects → (project)**. Issues already created stay.
