-- Stats: what happened to everything SDKs sent, per project, category and hour: accepted, filtered,
-- rate limited, over quota, discarded by the SDK itself (client reports).

CREATE TABLE stats_hourly (
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    hour       timestamptz NOT NULL,
    category   text NOT NULL, -- error, transaction, span, log, session, replay, profile, attachment, metric, feedback
    outcome    text NOT NULL, -- accepted, filtered, rate_limited, over_quota, client_discarded, invalid
    count      bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (project_id, hour, category, outcome)
);
CREATE INDEX stats_hourly_org_idx ON stats_hourly (org_id, hour);
ALTER TABLE stats_hourly ENABLE ROW LEVEL SECURITY;
CREATE POLICY stats_hourly_tenant ON stats_hourly FOR SELECT USING (org_id = app_org_id());
GRANT SELECT ON stats_hourly TO errorlens_app;
