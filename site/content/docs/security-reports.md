---
title: Content Security Policy reports
description: Send your site's Content Security Policy violation reports to ErrorLens: see what your policy blocks, grouped by directive and blocked host, without the browser-extension noise.
section: Features
order: 3.5
seo_title: CSP Violation Reports
---

A [Content Security Policy](https://developer.mozilla.org/docs/Web/HTTP/CSP) tells browsers what your pages may load. When a browser blocks something, it can report it — and ErrorLens turns those reports into issues, so you see a broken policy (or an injected script) the way you see errors.

## Set it up

Your project's report URL is its DSN turned around: the host, `/api/<project-id>/security/`, and the key as `sentry_key`. Put it in your policy:

```text
Content-Security-Policy: default-src 'self'; script-src 'self' cdn.example.com;
  report-uri https://errorlens.io/api/<project-id>/security/?sentry_key=<key>
```

For browsers that use the newer Reporting API, add `report-to` and an endpoint as well; ErrorLens accepts both formats:

```text
Reporting-Endpoints: csp="https://errorlens.io/api/<project-id>/security/?sentry_key=<key>"
Content-Security-Policy: ...; report-uri https://errorlens.io/api/...; report-to csp
```

To try a policy without breaking anything, send it as `Content-Security-Policy-Report-Only`: violations are reported but nothing is blocked. Reports say which mode they came from (the `csp.disposition` tag is `enforce` or `report`).

## What you see

Each violation becomes a warning-level issue named after what was blocked:

- *Blocked 'script' from 'evil.example.net'*
- *Blocked unsafe inline 'style'*
- *Blocked unsafe eval() 'script'*

Violations are grouped by directive and blocked host, so ten thousand page views blocking the same script are one issue with ten thousand events. The event shows the page, the full policy, the source file and line, and a code sample when the browser sends one. Search them like any issue — `csp.directive:script-src-elem`, `csp.blocked:evil.example.net`, `csp.disposition:report` — and set up [alerts](/docs/alerts/) for new ones.

Reports caused by browser extensions (`chrome-extension://`, `moz-extension://` and the like) are dropped, since your site didn't load them. Reports count against your event quota like other events, and [inbound filters](/docs/filters-and-limits/) and rate limits apply.
