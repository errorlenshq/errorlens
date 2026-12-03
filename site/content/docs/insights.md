---
title: Insights
description: See your database queries, outgoing HTTP calls, cache operations, queue messages and AI model calls across every transaction, with throughput, latency, errors, hit rates, tokens and cost.
section: Features
order: 3.3
seo_title: Database, HTTP, Cache, Queue and AI Call Insights
---

Transactions show one request at a time. **Insights** turns the spans inside them around: every query, outgoing call, cache lookup, queue message and AI model call, added up across all your transactions, so you can see which ones cost you the most time.

Open **Performance** and pick a tab: **Queries**, **Outgoing HTTP**, **Caches**, **Queues** or **AI calls**. Each shows totals, charts per hour (per day over 30 days), and a table you can sort. Click a row to see the transactions that use it, each with a link to its slowest example trace.

## What each tab shows

| Tab | Grouped by | Numbers |
|---|---|---|
| **Queries** | The query with its values taken out (`WHERE id = %s`) | calls per minute, average and p95 duration, total time spent, errors |
| **Outgoing HTTP** | Method and URL, with ids in the path replaced (`/charges/:id`); filter by host | calls, duration, share of 5xx and 4xx responses |
| **Caches** | The key with ids replaced (`session:*`) | reads, miss rate, average item size, duration |
| **Queues** | The queue (destination) name | messages published and processed, average time a message waited in the queue, errors |
| **AI calls** | The model | calls, duration, input and output tokens, cost, errors |

*Time spent* is the sum of all durations: a fast query run a million times can cost more than one slow one. It's the default sort.

## What the spans need

Insights reads the spans of your [transactions](/docs/performance/), so tracing must be on in your SDK. Spans are recognised by their op and data, the same names other SDKs and OpenTelemetry use:

- **Queries**: op `db` or `db.*`, the query as the description, `db.system` in the data. OpenTelemetry spans with `db.query.text` (or `db.statement`) count too. `BEGIN`, `COMMIT` and similar statements are left out.
- **Outgoing HTTP**: op `http.client`, `"GET https://host/path"` as the description, `http.response.status_code` in the data. ErrorLens SDKs record these automatically; OpenTelemetry client spans with `http.request.method` count too.
- **Caches**: op `cache.get` or `cache.put`, with `cache.key`, `cache.hit` (true or false) and optionally `cache.item_size` in the data.
- **Queues**: op `queue.publish` for sending and `queue.process` for handling, with `messaging.destination.name` and optionally `messaging.system` and `messaging.message.receive.latency` (milliseconds the message waited). A consumer transaction whose op is `queue.process` counts as a processed message itself.
- **AI calls**: op starting with `gen_ai.` (for example `gen_ai.chat`), with `gen_ai.request.model`, `gen_ai.usage.input_tokens` and `gen_ai.usage.output_tokens`. For cost, send `gen_ai.usage.cost` in US dollars; ErrorLens doesn't guess prices, which change often.

For example, in Python:

```python
with errorlens.start_span("cache.get", key) as span:
    value = redis.get(key)
    span.set_data("cache.key", key)
    span.set_data("cache.hit", value is not None)
```

Token counts are kept even though their names contain "token": the [data scrubber](/docs/data-scrubbing/) only spares numbers under `gen_ai.usage.*`, so a secret sent under a similar name is still removed.

## How long it's kept

Insights are kept as hourly totals for as long as the project keeps its data (its retention period). Percentiles (p50, p95) are computed per day, so with a project or host filter they cover whole days.
