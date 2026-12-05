---
title: SLOs and status pages
description: Service level objectives with error budgets and burn rates, and public status pages built from uptime monitors.
section: Features
order: 6.7
seo_title: SLOs, Error Budgets and Public Status Pages
---

## Service level objectives

Under **Performance → Service level objectives**, anyone but a viewer can set an objective for a project's transactions:

| Kind | A transaction is good when |
|---|---|
| **Availability** | it didn't fail (status `ok`, `cancelled` or `unknown`) |
| **Latency** | it took at most the threshold, e.g. 500 ms |

Each objective has a target (e.g. 99.9%) over a window of 7, 14, 28, 30 or 90 days, and can be limited to one transaction (`GET /api/orders`). ErrorLens shows:

- **Current**: the share of good transactions in the window.
- **Budget left**: the error budget is the share the target allows to be bad (0.1% for 99.9%). 100% means nothing spent; below 0 the objective is missed.
- **Burn rate** over the last hour and day: 1 spends the budget exactly over the window; 10 would spend a 30-day budget in 3 days.

To be told when a budget burns fast, add a [metric alert](/docs/alerts/) on the transaction failure rate or a latency percentile.

## Status pages

Under **Monitors → Status pages**, admins publish a page at `/status/<address>` that shows chosen [uptime monitors](/docs/uptime-monitors/): whether each is up and its daily uptime for the last 90 days. Only the monitor names appear, never the URLs being checked. The page needs no sign-in, is cached for a minute and asks search engines not to index it.

The same data is available as JSON at `/status/<address>.json`, for your own site or a chat bot.
