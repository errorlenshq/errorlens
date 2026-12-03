-- Web vitals. Page loads keep their measurements (LCP, INP, CLS, FCP, TTFB); a daily histogram per page
-- and vital gives percentiles for any period without reading every transaction.
ALTER TABLE transactions ADD COLUMN measurements jsonb NOT NULL DEFAULT '{}';

CREATE TABLE vitals_daily (
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    page        text NOT NULL,
    environment text NOT NULL,
    day         date NOT NULL,
    vital       text NOT NULL,
    bucket      smallint NOT NULL,     -- log-scale bucket, about 10% wide (see internal/perf/vitals.go)
    count       bigint NOT NULL,
    PRIMARY KEY (project_id, day, page, environment, vital, bucket)
);
CREATE INDEX vitals_daily_org_day_idx ON vitals_daily (org_id, day);
ALTER TABLE vitals_daily ENABLE ROW LEVEL SECURITY;
CREATE POLICY vitals_daily_tenant ON vitals_daily USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON vitals_daily TO errorlens_app;
