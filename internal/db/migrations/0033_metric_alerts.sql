-- Metric alerts: a value (an Explore aggregate, a custom metric, or a crash-free rate) checked every
-- minute against warning and critical thresholds; changes of state are sent to alert channels.

CREATE TABLE metric_alerts (
    id             uuid PRIMARY KEY,
    org_id         uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name           text NOT NULL,
    source         text NOT NULL CHECK (source IN ('explore', 'metric', 'crash_free')),
    query          jsonb NOT NULL,
    comparison     text NOT NULL DEFAULT 'above' CHECK (comparison IN ('above', 'below')),
    warning        double precision,
    critical       double precision NOT NULL,
    window_minutes int NOT NULL DEFAULT 60 CHECK (window_minutes BETWEEN 1 AND 10080),
    channel_ids    uuid[] NOT NULL DEFAULT '{}',
    enabled        boolean NOT NULL DEFAULT true,
    state          text NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'warning', 'critical')),
    last_value     double precision,
    last_checked   timestamptz,
    changed_at     timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX metric_alerts_due_idx ON metric_alerts (last_checked) WHERE enabled;
ALTER TABLE metric_alerts ENABLE ROW LEVEL SECURITY;
CREATE POLICY metric_alerts_tenant ON metric_alerts USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON metric_alerts TO errorlens_app;

ALTER TABLE alert_history ADD COLUMN metric_alert_id uuid REFERENCES metric_alerts (id) ON DELETE CASCADE;
