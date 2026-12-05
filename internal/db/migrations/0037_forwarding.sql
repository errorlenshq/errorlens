-- Data forwarding: every new error event of a project is also sent to the customer's own webhook,
-- Splunk (HTTP Event Collector) or S3-compatible bucket, after scrubbing.

CREATE TABLE data_forwarders (
    id           uuid PRIMARY KEY,
    org_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id   uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind         text NOT NULL CHECK (kind IN ('webhook', 'splunk', 's3')),
    config       jsonb NOT NULL DEFAULT '{}', -- url, index, bucket, region, prefix, endpoint, access key id
    secret       bytea NOT NULL DEFAULT '',   -- signing secret, HEC token or S3 secret key; encrypted when configured
    sealed       boolean NOT NULL DEFAULT false,
    enabled      boolean NOT NULL DEFAULT true,
    last_sent_at timestamptz,
    last_error   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX data_forwarders_project_idx ON data_forwarders (project_id) WHERE enabled;
ALTER TABLE data_forwarders ENABLE ROW LEVEL SECURITY;
CREATE POLICY data_forwarders_tenant ON data_forwarders USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON data_forwarders TO errorlens_app;
