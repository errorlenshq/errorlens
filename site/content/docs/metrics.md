---
title: Metrics
description: Send counters, gauges and distributions with tags from your code, and chart them as sums, averages, last values or percentiles, grouped by any tag.
section: Features
order: 3.4
seo_title: Custom Application Metrics with Tags
---

Errors and traces tell you what went wrong. Metrics count what your code does: orders placed, emails sent, items in a queue, how long an import took. Send them from your code with tags, and chart them under **Metrics**.

## Send metrics

There are three kinds:

| Kind | For | Charted as |
|---|---|---|
| **Counter** | Things that happen: orders, signups, retries | sum, or number of updates |
| **Gauge** | A current value: queue depth, open connections, cache size | last, average, min, max |
| **Distribution** | Values whose spread matters: latencies, sizes, amounts | average, p50, p75, p90, p95, p99, min, max, sum, count |

Python:

```python
import errorlens

errorlens.metrics.increment("orders.placed", tags={"plan": "pro", "region": "eu"})
errorlens.metrics.gauge("queue.depth", len(queue))
errorlens.metrics.distribution("checkout.latency", 182.5, unit="millisecond")

with errorlens.metrics.timing("import.run"):  # milliseconds, as a distribution
    run_import()
```

JavaScript (Node and browser):

```js
import * as ErrorLens from "@errorlenshq/node"; // or @errorlenshq/browser

ErrorLens.metrics.increment("orders.placed", 1, { tags: { plan: "pro" } });
ErrorLens.metrics.gauge("queue.depth", queue.length);
ErrorLens.metrics.distribution("checkout.latency", 182.5, { unit: "millisecond" });
await ErrorLens.metrics.timing("import.run", () => runImport());
```

The SDKs add values up in memory and send them every 10 seconds, so a counter in a hot loop costs nothing on the network. The release and environment are added as tags.

Other SDKs can send an envelope item of type `statsd` with one metric per line:

```text
orders.placed@none:1|c|#plan:pro,region:eu|T1767225600
checkout.latency@millisecond:182.5:90.1|d|T1767225600
queue.depth:12|g
```

## Chart them

Open **Metrics**, pick a metric, and choose how to add it up. **Group by** a tag to get one line per value (the 10 largest are shown); filter with `tag:value`. Over 7 days or less the chart has a point per hour, over longer periods per day. Percentiles are computed per day, with about 5% precision.

## Names, tags and limits

- Names start with a letter and use letters, digits and `_ . - /`, up to 150 characters. Units are a word like `millisecond`, `byte` or `none`.
- Up to 10 tags per value. Tag names use letters, digits and `_ . - /` (up to 32 characters); values are cut at 200 characters.
- Tag values go through the [data scrubber](/docs/data-scrubbing/): a tag called `api_key` or `password` is stored as `[Filtered]`.
- A project can have up to 500 metric names, and each metric up to 1,000 different tag combinations per hour. Values past these limits are dropped, so don't put ids (user ids, order ids) in tags.
- Sets (`|s`) aren't supported yet and are ignored.

Metrics are kept for as long as the project keeps its data (its retention period).
