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

## Fix suggestions (opt-in)

ErrorLens can ask **your own model** for a likely root cause and fix of an issue. It is off until an admin turns it on under **Settings → Integrations → Fix suggestions** with:

- the base URL of any OpenAI-compatible chat completions API (`…/v1`): a hosted provider, a gateway, or a local model such as Ollama, vLLM or LM Studio (plain `http://` and private addresses only on a self-hosted server with `ERRORLENS_ALLOW_PRIVATE_WEBHOOKS=true`);
- the model's name;
- an API key, if the API needs one. It is encrypted with the organization's key when [encryption](/docs/encryption/) is on and never shown again.

Then **Suggest a fix** on an issue sends that issue's error message and the stack trace of its latest event, with source lines, after [data scrubbing](/docs/data-scrubbing/). Users, request data, breadcrumbs, tags and contexts are never sent, and nothing is sent unless someone presses the button. Each request is in the audit log. An organization can ask 60 times an hour.

ErrorLens itself does not train on or keep what goes to the model; what your provider does with it is governed by your agreement with them, which is why a local model is an option.
