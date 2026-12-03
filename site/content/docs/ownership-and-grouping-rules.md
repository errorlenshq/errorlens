---
title: Ownership and grouping rules
description: Assign new ErrorLens issues automatically by file path, URL, tag or error type, and decide which errors are grouped into one issue with per-project grouping rules.
section: Features
order: 2.5
seo_title: Issue Ownership & Grouping Rules
---

Each project has two sets of rules, under **Settings → Projects → (project)**:

- **Ownership rules** assign every new issue to the person who owns that part of the code.
- **Grouping rules** decide which errors become one issue, when the [normal grouping](/docs/issues/#how-events-are-grouped) splits or joins them the wrong way.

Only admins and owners can change them. Changes apply to new events within 30 seconds; issues that already exist keep their assignee and grouping.

## Matchers

Both kinds of rule start with one or more matchers. A matcher is `key:pattern`, and `*` in the pattern matches anything. When a line has several matchers, all of them must match.

| Matcher | Matches |
|---|---|
| `path:src/billing/*` | any stack frame's file. A pattern that doesn't start with `/` or `*` also matches below any folder, so `billing/*` matches `/srv/app/billing/charge.py`. |
| `module:billing.*` | any frame's module (or package), or the exception's module |
| `function:charge` | any frame's function |
| `type:CardError` | the exception type |
| `value:*declined*` | the exception message |
| `message:*timeout*` | the event's message, or its title when it has none |
| `url:*/checkout/*` | the URL of the request the error happened in |
| `level:error` | the level |
| `environment:production` | the environment |
| `release:2.4.*` | the release |
| `tags.service:payments` | a tag's value; any tag name works after `tags.` |

Paths, modules, functions, types, URLs, environments and releases are case-sensitive; messages, values and levels are not. Put a pattern containing spaces in quotes: `message:"*connection reset*"`. `#` starts a comment.

## Ownership rules

Write matchers, then the email of one or more owners:

```text
# the last matching line wins
path:src/*                      lead@example.com
path:src/billing/*              ann@example.com bob@example.com
url:*/admin/*                   ops@example.com
tags.service:search             sam@example.com
type:TimeoutError level:error   ops@example.com
```

When an event creates a new issue, ErrorLens finds the **last** line that matches it and assigns the issue to that line's first owner who is still a member of the organization (so you can list a backup). Put broad rules first and specific ones after them, like the `src/*` and `src/billing/*` lines above. The issue's activity shows *assigned it to Ann (ownership rule, line 2)*.

Owners must be members of the organization when you save the rules. Issues that already have an assignee are never reassigned, and an issue nobody's rule matches stays unassigned.

## Grouping rules

Write matchers, `->`, and the fingerprint the matching events should share:

```text
# the first matching line wins
type:TimeoutError                    -> timeouts
message:"*connection reset*"         -> network-errors
type:CardError value:*declined*      -> card-declined
path:vendor/*                        -> {{ default }}, vendor
```

Events matching the same line get the same fingerprint and so become one issue: every `TimeoutError`, from whatever code, is one *timeouts* issue. Several parts separated by commas form one fingerprint. `{{ default }}` stands for the normal fingerprint, so the last line keeps the usual grouping but separates errors in vendored code from the same errors elsewhere.

The **first** matching line wins. A fingerprint your SDK sets itself ([custom fingerprints](/docs/issues/#custom-fingerprints)) takes precedence over these rules.

Grouping rules change where new events go; they don't move events already stored. To combine issues that already exist, [merge them](/docs/issues/#merging-issues).

## Similar issues

Independently of any rules, an issue's page lists up to ten **similar issues** in the same project:

- **same stack**: raised through the same in-app code, even with a different error type or message;
- **same location**: raised in the same function;
- **same error type**.

Issues sharing the stack rank first. If one of them is really the same bug, click **Merge** next to it.
