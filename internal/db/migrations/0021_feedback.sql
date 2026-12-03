-- User feedback: what people wrote in a feedback widget or crash-report form, optionally about an error.
CREATE TABLE feedback (
    id          uuid PRIMARY KEY,
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    event_id    uuid,                          -- the error it is about, if any
    name        text NOT NULL DEFAULT '',
    email       text NOT NULL DEFAULT '',
    message     text NOT NULL,
    url         text NOT NULL DEFAULT '',      -- the page it was sent from
    environment text NOT NULL DEFAULT '',
    release     text NOT NULL DEFAULT '',
    source      text NOT NULL DEFAULT 'api',   -- widget, crash-report, api
    status      text NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'resolved', 'spam')),
    received_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX feedback_org_received_idx ON feedback (org_id, received_at DESC);
CREATE INDEX feedback_event_idx ON feedback (project_id, event_id) WHERE event_id IS NOT NULL;
ALTER TABLE feedback ENABLE ROW LEVEL SECURITY;
CREATE POLICY feedback_tenant ON feedback USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON feedback TO errorlens_app;
