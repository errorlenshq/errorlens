---
title: Release health
description: See crash-free sessions, crash-free users and adoption for every release in ErrorLens, from the sessions your SDK reports, so you know whether a new version is safe to roll out further.
section: Features
order: 8.5
seo_title: Release Health, Crash-Free Sessions & Adoption
---

Errors tell you *what* broke. Release health tells you *how many people* it hit: of all the times someone used your app on this version, how often did it crash?

It is built from **sessions**. A session is one use of your app: an app launch on mobile or desktop, a page load in the browser, or one request on a server. The SDK reports when a session starts and how it ends, and ErrorLens counts them per release and environment.

## What you see

The **Releases** page shows, for each release:

| Column | Meaning |
|---|---|
| **Crash-free sessions** | Share of sessions that did not end in a crash |
| **Crash-free users** | Share of users who had no crash on this release |
| **Adoption** | This release's share of the project's sessions in the last 24 hours |

Rates of 99.5% and up are shown green, 98–99.5% amber, below 98% red.

Click a release to open its page:

- the same numbers for any period from 24 hours to 90 days, for all environments or one;
- sessions per hour or day, and crashed sessions per hour or day, each on its own scale;
- how the sessions split into healthy, with handled errors, abnormal and crashed;
- each environment's crash-free rate;
- the issues first seen in the release.

## How sessions are counted

Each session ends in one of these states:

| State | Meaning |
|---|---|
| Healthy | Ended normally with no errors |
| Errored | Had at least one handled error, but carried on |
| Crashed | Ended in an unhandled error (the app or page died) |
| Abnormal | Ended without a clean exit: the app was killed or hung |

*Crash-free sessions* is 1 − crashed ÷ all sessions. A session that sends several updates (started, had an error, crashed) is counted once, even if the SDK sends an update twice. Sessions count toward the hour they started in.

*Crash-free users* needs the SDK to send a user id with the session (most SDKs use the id, email or username you set on the user). ErrorLens stores only a hash of it, so it can count users without keeping who they are. Without user ids the column shows "—".

## Turning it on

Release health only needs two things from your SDK:

1. **A release.** Sessions without a release are dropped, because the numbers are per release. See [Releases](/docs/releases-source-maps/#releases).
2. **Session tracking.** Many SDKs that speak the standard envelope protocol report sessions by default — usually mobile, desktop and browser SDKs — and server SDKs can send pre-counted sessions per minute. Look for an option such as `autoSessionTracking` or `auto_session_tracking` in your SDK's documentation, and see [Other languages](/docs/other-sdks/).

ErrorLens' own [Python](/docs/python/), [Node.js](/docs/javascript-node/) and [browser](/docs/javascript-browser/) SDKs don't report sessions yet.

## Sending sessions yourself

Sessions are envelope items, sent to `POST /api/<project-id>/envelope/` with your DSN key like any event. One session, as it starts and then as it ends:

```text
{}
{"type":"session"}
{"sid":"7a3b…","did":"user-42","init":true,"started":"2026-05-01T12:00:00Z","status":"ok","errors":0,"attrs":{"release":"app@1.4.0","environment":"production"}}
```

```text
{}
{"type":"session"}
{"sid":"7a3b…","did":"user-42","started":"2026-05-01T12:00:00Z","status":"exited","errors":0,"attrs":{"release":"app@1.4.0","environment":"production"}}
```

`status` is `ok` while the session runs, then `exited`, `crashed` or `abnormal`; `errors` counts handled errors. Or send counts you have already added up, one row per started minute:

```text
{}
{"type":"sessions"}
{"aggregates":[{"started":"2026-05-01T12:00:00Z","exited":118,"errored":3,"crashed":1}],"attrs":{"release":"api@2.3.0","environment":"production"}}
```

Limits: 100 session items per envelope, 100 rows per `sessions` item, and start times no older than 30 days. Sessions don't count toward your [event quota](/docs/usage-quotas/).

## Retention

Session counts and user hashes are kept for the project's retention period, like events.
