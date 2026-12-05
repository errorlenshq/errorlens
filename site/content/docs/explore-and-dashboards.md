---
title: Explore and dashboards
description: Chart any count, duration percentile or failure rate over errors, transactions, spans and logs, grouped and filtered, and collect the charts in shared dashboards.
section: Features
order: 3.7
seo_title: Explore Queries and Custom Dashboards
---

**Dashboards → Explore** answers questions the fixed pages don't: which release has the most affected users, how p95 of checkout changed by region, which hosts your slow queries go to.

## Build a query

| Data | Show | Group by and filter on |
|---|---|---|
| Errors | events, users affected, issues | project, level, release, environment, platform, title, issue, any tag |
| Transactions | count, average, p50–p99 and max duration, failure rate | project, transaction, op, status, release, environment, any tag |
| Spans | count, average duration, total time, errors | project, module (db, http, cache, queue, ai), group, system, transaction |
| Logs | count | project, severity, release, environment, body, any attribute |

Pick a period from the last hour to 90 days. With a group, the five largest groups are charted and every group is listed below. Filters are **is**, **is not** and **contains**; tags are written `tag:name`.

Show the result as a line chart, bars, a table or one number. The address of the page holds the query, so you can share it.

## Dashboards

**Add to dashboard** puts the chart on a new or existing dashboard. Dashboards belong to the organization: everyone can view them, members and up can change them. A new dashboard starts with a few useful charts. Under **Edit** you can move and remove charts and add [custom metrics](/docs/metrics/).

## Limits

A query may run for at most 20 seconds: for long periods over many transactions, add filters or pick a shorter period. Queries only see your own organization's data, and only the fields above can be used, so they can't read anything else.
