---
title: Attachments
description: Keep the files your SDK attaches to an error — log files, screenshots, configuration dumps — next to the event, encrypted at rest when you configure a key.
section: Features
order: 2.8
seo_title: Error Attachments
---

SDKs can attach files to an error event: the last lines of a log file, a screenshot, a configuration dump. ErrorLens stores them with the event, and the event's page lists them under **Attachments** with their type and size.

- **Download** saves the file. Files are always downloaded, never opened in the dashboard, so an attached HTML or SVG file can't run there. Every download is recorded in the [audit log](/docs/security/).
- **Preview** shows small text files (up to 256 KB: logs, JSON, CSV, YAML) as plain text on the page.

## Limits and storage

- Up to 10 MB per file and 20 files per event; larger files are skipped and the event is kept.
- Files are kept only with an event that was accepted: if the event is filtered or rate limited, its files are dropped too.
- They are kept for the project's retention period, like the event.
- With an [encryption key](/docs/encryption/) configured, every file is encrypted with the organization's key before it is stored.
- Attachments don't count against your event quota.

## Turning attachments off

Data scrubbing can't look inside files. If attachments might contain personal data, turn off **Store files the SDK attaches to errors** under **Settings → Projects → (project) → Privacy**. The SDK keeps sending them, and ErrorLens discards them as they arrive.

## Sending attachments

Attachments travel in the same envelope as the event, as `attachment` items. SDKs that speak the [standard envelope protocol](/docs/other-sdks/) and support attachments — most of them have a scope method for it — work without any setup; the file name, content type and attachment type they send are kept. ErrorLens' own SDKs don't add attachments yet.

A hand-written envelope with one file looks like this (each line is separate; `length` is the file's size in bytes):

```text
{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc"}
{"type":"event"}
{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc","exception":{"values":[{"type":"ImportError","value":"bad row"}]}}
{"type":"attachment","length":22,"filename":"import.log","content_type":"text/plain"}
row 41: missing email
```
