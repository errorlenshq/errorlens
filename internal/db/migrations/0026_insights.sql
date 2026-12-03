-- Insights: spans of a kind (database queries, outgoing HTTP calls, cache operations, queue messages,
-- AI model calls) rolled up per hour by what they did and the transaction they ran in.

CREATE TABLE span_hourly (
    org_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id   uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    module       text NOT NULL CHECK (module IN ('db', 'http', 'cache', 'queue', 'ai')),
    grp          text NOT NULL,             -- normalized query, METHOD url, key pattern, queue name or model
    transaction  text NOT NULL,
    hour         timestamptz NOT NULL,
    system       text NOT NULL DEFAULT '',  -- database system, host, cache system, messaging system or AI provider
    count        bigint NOT NULL,
    errors       bigint NOT NULL DEFAULT 0, -- failed spans (HTTP 5xx, error status)
    client_errors bigint NOT NULL DEFAULT 0, -- HTTP 4xx
    sum_ms       double precision NOT NULL,
    hits         bigint NOT NULL DEFAULT 0, -- cache hits
    reads        bigint NOT NULL DEFAULT 0, -- cache reads (hits + misses); queue messages processed
    bytes        bigint NOT NULL DEFAULT 0, -- response or item sizes
    wait_ms      double precision NOT NULL DEFAULT 0, -- time messages waited in the queue
    tokens_in    bigint NOT NULL DEFAULT 0,
    tokens_out   bigint NOT NULL DEFAULT 0,
    cost         double precision NOT NULL DEFAULT 0, -- USD, as reported by the SDK
    sample_trace text NOT NULL DEFAULT '',  -- the slowest span's trace this hour
    sample_ms    double precision NOT NULL DEFAULT 0,
    PRIMARY KEY (project_id, module, grp, transaction, hour)
);
CREATE INDEX span_hourly_org_module_hour_idx ON span_hourly (org_id, module, hour);

CREATE TABLE span_daily_hist (
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    module     text NOT NULL,
    grp        text NOT NULL,
    day        date NOT NULL,
    bucket     smallint NOT NULL,
    count      bigint NOT NULL,
    PRIMARY KEY (project_id, module, grp, day, bucket)
);
CREATE INDEX span_daily_hist_org_module_day_idx ON span_daily_hist (org_id, module, day);

ALTER TABLE span_hourly ENABLE ROW LEVEL SECURITY;
CREATE POLICY span_hourly_tenant ON span_hourly USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
ALTER TABLE span_daily_hist ENABLE ROW LEVEL SECURITY;
CREATE POLICY span_daily_hist_tenant ON span_daily_hist USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON span_hourly, span_daily_hist TO errorlens_app;
