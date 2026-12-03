---
title: Web vitals
description: See how fast your pages load and respond for real visitors in ErrorLens, with LCP, INP, CLS, FCP and TTFB per page, a performance score, and the slowest page loads.
section: Features
order: 3.2
seo_title: Web Vitals Monitoring (LCP, INP, CLS)
---

Web vitals measure what visitors feel: how long until the page shows its main content, how quickly it reacts to a click, and whether things jump around while it loads. ErrorLens collects them from real page loads in your visitors' browsers and shows them under **Performance → Web vitals**.

## The vitals

| Vital | Measures | Good | Poor |
|---|---|---|---|
| **LCP** Largest Contentful Paint | when the biggest image or text block appears | ≤ 2.5 s | > 4 s |
| **INP** Interaction to Next Paint | how long the page takes to respond to clicks, taps and key presses | ≤ 200 ms | > 500 ms |
| **CLS** Cumulative Layout Shift | how much content moves around unexpectedly | ≤ 0.1 | > 0.25 |
| **FCP** First Contentful Paint | when the first text or image appears | ≤ 1.8 s | > 3 s |
| **TTFB** Time to First Byte | how long the server takes to start answering | ≤ 800 ms | > 1.8 s |

Between good and poor is *needs improvement*. These are the thresholds Google uses.

Each number is the **75th percentile (p75)**: three in four page loads were at least this fast. A page is in good shape when its p75 is good, which means most visitors had a good experience, not just the average one.

## Performance score

The **performance score** (0–100) sums the vitals up in one number. Each vital's p75 gets a score on the same curve Lighthouse uses, and they are weighted: LCP 30%, INP 30%, CLS 15%, FCP 15%, TTFB 10%. A vital with no data (INP on a page nobody clicked) is left out and the others count more. 90 and above is good, below 50 is poor.

## What you see

**Web vitals** shows, for the period, project and environment you pick:

- the performance score and each vital's p75, with the share of good, needs-improvement and poor page loads as a coloured bar;
- the p75 per day of the vital you click on;
- your 50 busiest pages with their page loads, score and every vital.

Click a page to see the same for that page alone, and its **slowest page loads**, sorted by the vital you picked. Each links to its trace, where the page load's vitals are shown next to its network and resource timing.

Pages are grouped by path. The query string is ignored, and path segments that look like ids become `:id`, so `/orders/1832` and `/orders/77` are both `/orders/:id`.

## Turning it on

Web vitals come with page-load tracing in the [browser SDK](/docs/javascript-browser/):

```js
ErrorLens.init({ dsn: "…", tracesSampleRate: 0.2 });
```

Every sampled page load carries its LCP, FCP, CLS and TTFB. INP is only known once the visitor leaves (or, in a single-page app, changes route), so it is sent then, for the page they were on. A sample rate of 10–20% gives reliable numbers for busy pages and keeps the volume down.

Other browser SDKs that speak the standard envelope protocol work too: they send the same values in the page-load transaction's `measurements`, and INP in a standalone `span` item. See [Other languages](/docs/other-sdks/).

## Retention

Page loads, like other [transactions](/docs/performance/), and the daily per-page numbers behind the charts are kept for the project's retention period.
