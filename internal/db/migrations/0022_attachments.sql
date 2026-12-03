-- Files SDKs attach to error events (logs, screenshots, config dumps, view hierarchies). Kept for the
-- project's retention period. With an encryption key configured, data holds ciphertext (sealed = true).
CREATE TABLE attachments (
    id           uuid PRIMARY KEY,
    org_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id   uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    event_id     uuid NOT NULL,
    name         text NOT NULL,
    content_type text NOT NULL DEFAULT 'application/octet-stream',
    kind         text NOT NULL DEFAULT 'event.attachment', -- the SDK's attachment_type
    size         int NOT NULL,
    sealed       boolean NOT NULL DEFAULT false,
    data         bytea NOT NULL,
    received_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX attachments_event_idx ON attachments (project_id, event_id);
CREATE INDEX attachments_received_idx ON attachments (received_at);
ALTER TABLE attachments ENABLE ROW LEVEL SECURITY;
CREATE POLICY attachments_tenant ON attachments USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, DELETE ON attachments TO errorlens_app;

-- Projects can turn attachment storage off (on by default: an SDK only sends what the developer attached).
ALTER TABLE projects ADD COLUMN store_attachments boolean NOT NULL DEFAULT true;
