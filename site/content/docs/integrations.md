---
title: Integrations
description: Create GitHub, GitLab, Jira and Linear issues from ErrorLens issues, link repositories for suspect commits and source links, and send alerts to chat and on-call tools.
section: Features
order: 6.5
seo_title: GitHub, GitLab, Jira and Linear Integrations
---

## Issue trackers

Under **Settings → Integrations**, an admin adds a tracker with an API token:

| Tracker | Needs |
|---|---|
| GitHub | a fine-grained token with *Issues: read and write* on the repository, and `owner/name`; for GitHub Enterprise, its URL |
| GitLab | an access token with the `api` scope, and the project path; for self-managed GitLab, its URL |
| Jira Cloud | the site URL, the project key, an account email and its API token; issues are created as *Bug* |
| Linear | a personal API key and the team's ID |

On an issue, **Linked issues → Create issue** opens one in the tracker with the title, location, level, event count and a link back. Links show in the issue's activity. Tokens are encrypted with the organization's key (when [encryption](/docs/encryption/) is on) and never shown again; requests to self-hosted servers go through the same protections as webhooks.

## Repositories and source links

See [Commits and deploys](/docs/commits-and-deploys/): send release commits from CI for suspect commits, map stack-trace paths to repository files for **Open in repository** links, and resolve issues with `Fixes EL-123`.

## Alerts

Alerts go to email, Slack, Microsoft Teams, Discord, PagerDuty, Opsgenie, Telegram or a signed webhook: see [Alerts](/docs/alerts/).
