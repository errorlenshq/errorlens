---
title: Session replay
description: Watch what a visitor saw before an error, recorded in the browser with text, inputs and media masked before anything leaves the page.
section: Features
order: 3.5
seo_title: Session Replay with Privacy Masking
---

A stack trace says where the code failed. A replay shows what the visitor did first: the pages, the clicks, the scrolling. ErrorLens records it in the browser with [rrweb](https://github.com/rrweb-io/rrweb) and plays it back next to the error.

## Turn it on

Install rrweb next to the browser SDK and pass its `record` function. The SDK doesn't bundle rrweb, so pages without replay don't download it.

```bash
npm install @errorlenshq/browser rrweb
```

```js
import * as ErrorLens from "@errorlenshq/browser";
import { record } from "rrweb";

ErrorLens.init({
  dsn: "https://<key>@errorlens.io/<project>",
  replay: {
    record,
    sessionSampleRate: 0.05, // record 5% of sessions from the start
    onErrorSampleRate: 1,    // for the rest, keep the last minute in memory and send it if an error happens
  },
});
```

With `onErrorSampleRate`, nothing is sent unless an error happens: the last minute stays in the visitor's browser and is thrown away otherwise. Once an error happens, the recording continues and is sent like a recorded session.

A replay follows the visitor across page loads in the same tab, ends after 15 minutes without activity, and lasts at most an hour.

## Privacy

Masking happens in the browser, before anything is sent:

- **All text** is replaced with `*`, keeping its length and layout.
- **All inputs** are masked, whatever their type.
- **Images, video, audio, canvas, SVG and iframes** are replaced by empty boxes of the same size.
- Anything with `data-errorlens-block` or the class `el-block` is never recorded.

You can loosen this for pages without personal data:

```js
replay: {
  record,
  maskAllText: false,   // only elements with class "el-mask" are masked
  blockAllMedia: false, // keep images (only their URLs are recorded)
  block: ".account-panel, #card-form", // never record these
}
```

Inputs stay masked unless you also set `maskAllInputs: false`. Leave it on for anything with passwords, payment details or personal data.

On the server, URLs and the user's email go through the [data scrubber](/docs/data-scrubbing/), and IP addresses follow the project's IP setting. Recordings are encrypted at rest when an [encryption key](/docs/encryption/) is set. Every time someone watches a replay it is recorded in the audit log.

To stop storing replays for a project, untick **Store session replays** under **Settings → Projects → (project)**.

## Watch them

**Replays** lists recent sessions with the user, the first page, the length and the number of errors; search by user or URL, or show only sessions with errors. A replay shows the recording with play, speed and a timeline, and next to it the errors (click the time to jump to just before one), traces and pages.

Errors that happened during a replay have a **Watch replay** link on their issue page.

The player shows the recorded page in a sandbox: scripts in it never run, and it can't load anything from other sites, so images and fonts that weren't recorded appear as blank boxes.

## Limits

- A recording segment can be up to 10 MB, and a replay up to 1,000 segments (the SDK sends one every 5 seconds).
- Replays are kept for the project's retention period, at most 90 days.
- Canvas and WebGL content isn't recorded.
