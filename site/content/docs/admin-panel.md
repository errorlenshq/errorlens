---
title: Admin panel
description: Run the whole server from one page — organizations, accounts, plans, background jobs and the server-wide audit log.
section: Self-hosting
order: 4.5
seo_title: Instance Admin Panel for Your Error Tracking Server
---

The **Admin** page is for whoever runs the server. It appears in the top bar for instance administrators only;
the account created during setup is one. Organization owners and admins don't see it and can't call its API.

Every change made here is written to the audit log with who made it and from which IP address.

## Overview

Counts for the whole server (organizations, users, projects, people signed in today, error events today and this
month, waiting and failed background jobs), error events per day for the last 30 days, the database's size and its
largest tables, and the server's settings: version, address, hosted or self-hosted mode, public sign-up, email,
billing and single sign-on. Settings come from the [environment](/docs/configuration/) and change on restart.

## Organizations

Search every organization and see its plan, this month's error events against its limit, members and projects.
Open one to see its members, projects and 30 days of usage, and to:

- **Change plan**: pick any built-in or custom plan; its limit applies at once.
- **Suspend**: members can't open the organization and its SDK keys are refused (within 30 seconds), until you lift
  the suspension. Nothing is deleted. You can note a reason.
- **Delete**: type the organization's slug and your password. It closes at once and its data is removed a couple of
  minutes later, exactly as when its owner deletes it. Refused while it has a running subscription.

## Users

Search accounts by email or name, or show only administrators, disabled accounts or unverified emails. Open one to
see their organizations and active sessions, and to:

- **Mark email verified**, **Sign out everywhere**, or **Reset 2FA** for someone who lost their device (they're
  signed out and can set it up again).
- **Disable**: they're signed out, can't sign in by password or single sign-on, and their API tokens stop working.
  Enable the account to undo it.
- **Make instance admin** (needs your password) or **Remove admin access** (signs them out).
- **Delete** (needs your password). Refused while they're the only owner of an organization.

You can't disable, demote or delete yourself here, so the server always keeps an administrator.

## Plans

Built-in plans come from the server: **Self-hosted** (no limit) on your own server, and **Free** plus the billing
plans on the hosted service. Create your own plans with a name, a monthly error-event limit (or no limit) and a
short description, then give them to any organization. Editing a plan's limit changes it for every organization on
the plan at once. A plan can be deleted once no organization is on it.

Only error events count toward a limit; performance data and logs keep arriving.

## Background jobs

Alerts, emails, uptime checks, organization purges and other work run as background jobs. The panel shows how many
are waiting, running and failed for each kind, and lists failed jobs with their last error. Retry or discard them one
at a time or all at once.

## Audit log

Every audited action on the server, newest first: sign-ins and failed sign-ins, membership and token changes,
organization deletions and every admin panel change. Filter by kind or search by email, organization, target or IP.

## Email

Shows which provider sends email and sends a test message. See [Email](/docs/email/).
