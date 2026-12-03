---
title: Issues and grouping
description: How ErrorLens groups errors into issues, how to search them (is:, level:, release:, tags, ranges), save searches, and assign, prioritize, comment on, resolve and archive issues.
section: Features
order: 1
seo_title: Issues and Error Grouping
---

Your apps may send thousands of error events, but most of them are the same few bugs. ErrorLens groups events with the same cause into an **issue**, so you see one row per problem, with how often it happens and when it started.

![The issues list](/screenshots/issues.webp "Each row is one issue: title, where it happened, project, last and first seen, a 24-hour graph and the event count")

## The issues list

**Issues** shows unresolved issues from all projects, newest activity first. Use the controls at the top to:

- switch between **Unresolved**, **Resolved**, **Archived** and **All**
- filter by project — or open a project's own path, like `/checkout-api/issues`
- filter by environment, such as `production` or `staging`
- sort by **Last seen**, **First seen**, **Events**, **Users** or **Priority**
- [search](#search) with filters like `level:error release:2.4.*`, or plain words for the title and location

Slow patterns found in traces, such as N+1 queries, appear here too, marked **Performance**: see [Performance issues](/docs/performance-issues/).

Each row shows the error type and message, the culprit (the function where it was raised), the project, its priority and assignee, when it was last and first seen, a graph of the last 24 hours, the total number of events and the number of users affected.

### Users affected

An event's user is identified by the first of `user.id`, `user.email`, `user.username` and `user.ip_address` the SDK sends. ErrorLens keeps only a hash of it for counting, and counts each user once per issue. Events without a user don't add to the count, so set the user in your SDK (`errorlens.set_user({"id": ...})`) to get a meaningful number. Sorting by **Users** puts the issues that hurt the most people first.

## Search

Type plain words to search issue titles and locations, or filters written as `key:value`. Combine as many as you like (up to 20) with spaces; an issue must match all of them.

| Filter | Matches |
|---|---|
| `is:unresolved`, `is:resolved`, `is:archived` | status — this replaces the status tabs |
| `is:regressed` | unresolved issues that came back after being resolved |
| `is:assigned`, `is:unassigned` | whether anyone is assigned |
| `assigned:me`, `assigned:ann@example.com`, `assigned:none` | who is assigned |
| `level:error` | the level: `fatal`, `error`, `warning`, `info`, `debug` |
| `priority:high` | the priority: `high`, `medium`, `low` |
| `category:performance` | [performance issues](/docs/performance-issues/) found in traces; `category:error` for errors |
| `project:checkout-api` | the project's slug |
| `environment:production` (or `env:`) | issues seen in that environment |
| `release:2.4.1` | issues seen in that release |
| `first_release:2.4.1` | issues that started in that release |
| `browser:Chrome`, `os:Windows`, any `tag:value` | issues with an event carrying that tag |
| `has:browser` | issues with an event that has that tag at all |
| `user.email:ann@example.com`, `user.id:42`, `user.username:`, `user.ip:` | issues that affected that user |
| `times_seen:>100` (or `events:`) | the event count; use `>`, `<`, `>=`, `<=` or an exact number |
| `users:>10` | the number of users affected |
| `age:-24h` | first seen within the last 24 hours (`m`, `h`, `d`, `w`); `age:+7d` means longer ago |
| `last_seen:-1h` | last seen within the last hour; also `last_seen:>2026-03-01` |

More ways to write a value:

- **Exclude** with `!` in front: `!environment:staging`, `!is:assigned`.
- **Any of a list** with brackets: `level:[error,fatal]`.
- **Wildcards** with `*`: `release:2.4.*`, `env:prod*`.
- **Spaces** inside quotes: `release:"web 1.0"`; quoted words search the title as one phrase: `"payment failed"`.

`user.email:` matches the user ErrorLens identified the event by — the first of id, email, username and IP the SDK sent — so search by `user.id:` when your SDK sends ids.

A mistake in a search, like `is:sleeping` or `times_seen:lots`, shows a message saying what's wrong instead of an empty list. **Search syntax** under the search box lists the filters; click one to try it.

### Saved searches

When a search is worth keeping — *my open issues*, *errors in production since the last release* — click **Save search** next to the box and give it a name. It's saved with the sort order and appears under **Saved searches** for one click next time.

Saved searches are personal: nobody else sees yours. Admins and owners can tick **Share with the organization** to make one available to every member, for example a team's triage view; only admins and owners can delete shared searches.

### Bulk actions

Tick the box on several rows (or the box in the header to select the whole page, up to 100 issues) and a bar appears with **Resolve**, **Archive until escalating**, **Unresolve**, **Assign to me** and a priority menu. Everything you change this way is recorded in each issue's activity, just as if you had changed it one at a time.

## How events are grouped

When an event arrives, ErrorLens computes a *fingerprint* from it. Events with the same fingerprint belong to the same issue. In order of precedence:

1. **Your own fingerprint**, if the SDK sends one (see below).
2. **The stack trace**: the exception types plus the *in-app* frames — your code, not libraries — identified by module or file and function name. Line numbers are ignored, so an issue stays the same when you edit unrelated code.
3. **The exception type and message**, when there is no stack trace.
4. **The message** alone, for messages captured with `capture_message`.

To change how a project groups errors without touching the SDK, use [grouping rules](/docs/ownership-and-grouping-rules/#grouping-rules).

Variable parts of messages are normalized first, so `Order 4471 not found` and `Order 9812 not found` are one issue. Numbers, UUIDs, email addresses, IP addresses, timestamps and long hex strings are all replaced. Generated names — build hashes in file names like `app.3f9a8b7c.js`, memory addresses and anonymous-function numbers — are normalized in stack frames too.

### Custom fingerprints

To split or merge issues yourself, set a fingerprint in the SDK. Use `{{ default }}` to extend the normal grouping rather than replace it:

```python
with errorlens.new_scope() as scope:
    scope.fingerprint = ["{{ default }}", tenant_id]   # one issue per tenant
    errorlens.capture_exception(err)
```

```js
ErrorLens.withScope((scope) => {
  scope.setFingerprint(["payment-provider-timeout"]); // all of these in one issue
  ErrorLens.captureException(err);
});
```

## Merging issues

Sometimes one bug shows up as several issues — say, the same failure raised from two code paths. Tick them in the list and click **Merge**. They become one issue: the one with the most events is kept, and the others' events, comments, environments, releases and users move into it. Its counts add up, and new events of the merged issues' fingerprints keep arriving in it.

Merging works within one project. Members, admins and owners can merge; the activity records who merged what.

To undo it, open the issue and use **Unmerge** next to the issue in **Merged issues**. That issue comes back on its own, with the events that carry its fingerprint and the new events that arrive for it afterwards. Comments made after the merge stay on the issue they were written on. Events stored before ErrorLens recorded fingerprints per event (older than this feature) stay in the merged issue.

An issue's page also lists [similar issues](/docs/ownership-and-grouping-rules/#similar-issues) — ones raised through the same code or in the same place — with a **Merge** button next to each. To always group certain errors together, use [grouping rules](/docs/ownership-and-grouping-rules/#grouping-rules) or a [custom fingerprint](#custom-fingerprints) in the SDK.

## Triage

Open an issue and use the controls at the top right. Members, admins and owners can change an issue; viewers can only look.

### Assignee

Pick a member of the organization to make them responsible for the issue, or let [ownership rules](/docs/ownership-and-grouping-rules/#ownership-rules) assign new issues by file path, URL or tag. Assigned issues show the person's name in the list. Only current members can be assigned; when someone leaves the organization, their issues become unassigned.

### Priority

Every new issue gets a priority of **high**, **medium** or **low**, so the list shows what to look at first:

| Event | Priority |
|---|---|
| `fatal`, or an error your code didn't catch (*unhandled*) | High |
| A handled `error` | Medium |
| `warning`, `info` and `debug` | Low |

Change it whenever you know better. ErrorLens never changes a priority you've set.

### Resolve

| Action | Effect |
|---|---|
| **Resolve** | You fixed it. It moves to *Resolved*. Any new event reopens it as a regression. |
| **Resolve in next release** | The fix ships in your next release. Events from the release the issue was last seen in — still running on users' devices — don't reopen it; an event from a **newer** release does. Shown when the issue has a release. |
| **Unresolve** | Move it back to the unresolved list. |

"Newer" is decided by when ErrorLens first saw each release, so it works with any version scheme: dates, SemVer or commit hashes.

### Archive

Archive an issue you don't want to look at now, and choose when it should come back:

| Choice | Comes back when |
|---|---|
| **Until it escalates** | It suddenly gets much more frequent than before you archived it. |
| **For 1 hour / 24 hours / 7 days** | That time has passed. |
| **Until 10 / 100 more events** | It has received that many more events. |
| **Forever** | Never, unless you unarchive it. |

*Escalating* compares the issue's rate since you archived it with its average over the 7 days before: it comes back when it is getting at least 5 times as many events per hour as before (and at least 10 in total), so a quiet issue doesn't come back for a single event. ErrorLens checks these conditions every few seconds and records why the issue came back in its activity. **Unarchive** brings it back right away.

## Activity and comments

Below the event, **Activity** is the issue's history: who assigned it, changed its priority, resolved or archived it, when it regressed and when it came back from the archive. Changes ErrorLens makes on its own are shown as *ErrorLens*.

Write a comment to share what you found — the cause, a link to the fix, who is looking at it. You can edit your own comments (an edited one says so) and delete them; admins and owners can also delete other people's comments, for example to remove something posted by mistake. Viewers can read comments but not write them.

## Regressions

If a **resolved** issue receives a new event, ErrorLens reopens it automatically and marks it as a **regression** — the fix didn't hold, or the bug came back in a new release. With **Resolve in next release**, only events from a newer release count. The regression is recorded in the activity with the release it came back in, and [alert rules](/docs/alerts/) can notify you about regressions separately from brand-new issues.

## Data retention

Events are kept for the project's retention period — 30 days unless changed under **Settings → Projects**. Issues whose events have all expired disappear from the list.
