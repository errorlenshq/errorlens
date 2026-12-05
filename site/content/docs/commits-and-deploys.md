---
title: Commits and deploys
description: Send each release's commits and deploys from CI to see suspect commits on issues, link stack frames to your repository, and resolve issues from commit messages.
section: Features
order: 2.6
seo_title: Suspect Commits, Deploy Tracking and Source Links
---

Tell ErrorLens which commits went into a release and where it was deployed, and every issue shows the commits most likely to have caused it.

## Send commits from CI

Run this in your repository after the build, with an API token that has the **releases:write** scope:

```bash
export ERRORLENS_URL=https://errorlens.example.com ERRORLENS_AUTH_TOKEN=el_... ERRORLENS_ORG=acme ERRORLENS_PROJECT=web
errorlens releases set-commits --release web@1.4.0 --from "$PREVIOUS_RELEASE_SHA"
```

It reads `git log` from `--from` (not included) to `HEAD`, or the last 50 commits without it, with the files each commit changed. The repository name comes from the `origin` remote; set `--repo acme/web` to override it. Sending commits for a release again replaces them.

Without the CLI, `POST /api/0/organizations/{org}/projects/{project}/releases/{release}/commits` with:

```json
{"commits": [{"id": "<sha>", "repository": "acme/web", "message": "...", "author_name": "...", "author_email": "...",
  "timestamp": "2026-12-01T10:00:00Z", "patch_set": [{"path": "src/cart.ts", "type": "M"}]}]}
```

## Record deploys

```bash
errorlens releases deploy --release web@1.4.0 --env production --name "deploy #42" --deploy-url "$CI_JOB_URL"
```

**Releases** shows each release's commits and where it was last deployed; the release page lists every deploy.

## Suspect commits

On an issue, **Suspect commits** lists up to three commits from the release the issue first appeared in (and the two before it) that changed a file in the stack trace. Commits that touched the frame where the error happened rank first.

## Resolve from a commit

Put `Fixes EL-123` (or `closes`, `resolves`; `ERRORLENS-123` works too) in a commit message, and issue 123 is resolved when that release's commits are sent. Events from the releases before it don't reopen the issue; later ones do, as a regression.

## Links to source files

Under **Settings → Projects → (project) → Source code**:

1. Add the repository by its `https://` address (GitHub, GitLab and Bitbucket links are supported). Repositories that commits mention are added automatically, without an address.
2. Add a code mapping: the **stack trace root** is the start of the paths in your stack traces (for example `/srv/app/` or `webpack:///./`), the **source root** is where those files are in the repository (for example `src/`), and the **branch** is used when the release has no commits.

Frames of your code then get an **Open in repository** link, at the exact commit of the release when its commits were sent.
