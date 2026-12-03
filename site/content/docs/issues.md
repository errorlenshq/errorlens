---
title: Issues and grouping
description: How ErrorLens groups errors into issues, how fingerprints work, and how to assign, prioritize, comment on, resolve and archive issues and track regressions.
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
- sort by **Last seen**, **First seen** or **Events**
- search the issue title and location (file and function)

Each row shows the error type and message, the culprit (the function where it was raised), the project, its priority and assignee, when it was last and first seen, a graph of the last 24 hours and the total number of events.

### Bulk actions

Tick the box on several rows (or the box in the header to select the whole page, up to 100 issues) and a bar appears with **Resolve**, **Archive until escalating**, **Unresolve**, **Assign to me** and a priority menu. Everything you change this way is recorded in each issue's activity, just as if you had changed it one at a time.

## How events are grouped

When an event arrives, ErrorLens computes a *fingerprint* from it. Events with the same fingerprint belong to the same issue. In order of precedence:

1. **Your own fingerprint**, if the SDK sends one (see below).
2. **The stack trace**: the exception types plus the *in-app* frames — your code, not libraries — identified by module or file and function name. Line numbers are ignored, so an issue stays the same when you edit unrelated code.
3. **The exception type and message**, when there is no stack trace.
4. **The message** alone, for messages captured with `capture_message`.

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

## Triage

Open an issue and use the controls at the top right. Members, admins and owners can change an issue; viewers can only look.

### Assignee

Pick a member of the organization to make them responsible for the issue. Assigned issues show the person's name in the list. Only current members can be assigned; when someone leaves the organization, their issues become unassigned.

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
