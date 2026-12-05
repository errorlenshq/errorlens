-- Opt-in fix suggestions with the organization's own model: any OpenAI-compatible chat completions API,
-- hosted or local. Off unless an admin turns it on; the key is sealed with the organization's key.
CREATE TABLE ai_settings (
    org_id     uuid PRIMARY KEY REFERENCES organizations (id) ON DELETE CASCADE,
    enabled    boolean NOT NULL DEFAULT false,
    base_url   text NOT NULL DEFAULT '',
    model      text NOT NULL DEFAULT '',
    api_key    bytea,
    sealed     boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE ai_settings ENABLE ROW LEVEL SECURITY;
CREATE POLICY ai_settings_tenant ON ai_settings USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON ai_settings TO errorlens_app;
