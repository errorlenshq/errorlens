---
title: User feedback
description: Collect what your users say when something breaks: a crash-report form after errors, your own feedback form over HTTP, and feedback widgets, linked to the error.
section: Features
order: 2.7
seo_title: User Feedback & Crash Reports
---

The people who hit an error often know what they were doing when it happened. ErrorLens stores their feedback next to the error, so you read *"I removed the last item and the total showed undefined"* right on the issue.

Feedback appears in two places:

- **Feedback** in the top bar lists everything users sent, newest first. Mark each one **Resolved** or **Spam** (members, admins and owners), search it, and filter by project.
- An issue's page shows **User feedback** about that issue's errors.

Feedback is kept for the project's retention period and doesn't count against your event quota. Messages pass through the project's [data scrubbing](/docs/data-scrubbing/) — a card number someone pastes is removed — and admins and owners can delete a piece of feedback for good, for example when someone asks for their data to be removed.

## Crash-report form

After an error, show a short form asking the user what happened. Load the form script with your DSN and the id of the error you just captured; it opens a dialog, sends the answer and links it to that error:

```js
const eventId = ErrorLens.captureException(err);
const s = document.createElement("script");
s.async = true;
s.src = "https://errorlens.io/api/embed/error-page/?" + new URLSearchParams({
  dsn: "https://<key>@errorlens.io/<project-id>",
  eventId,
  name: user?.name ?? "",      // optional: fill in what you know
  email: user?.email ?? "",
});
document.body.appendChild(s);
```

The texts are optional query parameters too: `title`, `subtitle`, `subtitle2`, `labelName`, `labelEmail`, `labelComments`, `labelSubmit`, `labelClose` and `successMessage`, so you can translate the form. It follows the visitor's light or dark mode, closes with Escape, and sends `__errorlens_reportdialog_closed__` with `window.postMessage` when it closes. SDKs with a built-in "report dialog" that is pointed at your ErrorLens DSN load the same form.

If your site has a content security policy, allow the script and the form's request: add your ErrorLens host to `script-src` and `connect-src`.

## Your own form

Send feedback from any form or backend with one request, authenticated with the DSN key like events:

```bash
curl -X POST "https://errorlens.io/api/<project-id>/feedback/?sentry_key=<key>" \
  -H "Content-Type: application/json" \
  -d '{"message": "The pay button did nothing", "name": "Ann", "email": "ann@example.com",
       "url": "https://shop.example.com/pay", "eventId": "<error id, optional>",
       "release": "web@2.4.1", "environment": "production"}'
```

Only `message` is required (up to 4,096 characters). `eventId` links the feedback to an error, so it shows on that issue. An `email` that isn't a valid address is dropped, and so is a `url` that isn't `http://` or `https://`. The answer is `204 No Content`; too many requests from one project in a short time get `429`.

## Feedback widgets

SDKs that send feedback in envelopes — the `feedback` item of current feedback widgets, or the `user_report` item of older SDKs — work without any setup: the feedback arrives with the error it is about, and the page it was sent from.
