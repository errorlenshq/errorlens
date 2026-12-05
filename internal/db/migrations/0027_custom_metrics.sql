-- Custom metrics sent by SDKs: counters, gauges and distributions with tags.

CREATE TABLE metric_names (
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name       text NOT NULL,
    type       text NOT NULL CHECK (type IN ('c', 'g', 'd')),
    unit       text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, name)
);
CREATE INDEX metric_names_org_idx ON metric_names (org_id, last_seen DESC);

CREATE TABLE metric_hourly (
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name       text NOT NULL,
    type       text NOT NULL,
    tags_key   text NOT NULL,          -- canonical "k=v,k=v"
    hour       timestamptz NOT NULL,
    unit       text NOT NULL DEFAULT '',
    tags       jsonb NOT NULL DEFAULT '{}',
    count      bigint NOT NULL,
    sum        double precision NOT NULL,
    min        double precision NOT NULL,
    max        double precision NOT NULL,
    last       double precision NOT NULL,
    last_ts    timestamptz NOT NULL,
    PRIMARY KEY (project_id, name, type, tags_key, hour)
);
CREATE INDEX metric_hourly_org_name_hour_idx ON metric_hourly (org_id, name, hour);

CREATE TABLE metric_daily_hist (
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name       text NOT NULL,
    tags_key   text NOT NULL,
    day        date NOT NULL,
    bucket     smallint NOT NULL,
    count      bigint NOT NULL,
    PRIMARY KEY (project_id, name, tags_key, day, bucket)
);

ALTER TABLE metric_names ENABLE ROW LEVEL SECURITY;
CREATE POLICY metric_names_tenant ON metric_names USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
ALTER TABLE metric_hourly ENABLE ROW LEVEL SECURITY;
CREATE POLICY metric_hourly_tenant ON metric_hourly USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
ALTER TABLE metric_daily_hist ENABLE ROW LEVEL SECURITY;
CREATE POLICY metric_daily_hist_tenant ON metric_daily_hist USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON metric_names, metric_hourly, metric_daily_hist TO errorlens_app;
