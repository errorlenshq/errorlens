-- Profiling: sampled call stacks recorded by SDKs during a transaction. The raw profile is stored
-- compressed (encrypted with a key configured); per-function time is rolled up per day for the
-- "slowest functions" view.

CREATE TABLE profiles (
    id               uuid NOT NULL,
    org_id           uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id       uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    transaction_id   uuid,
    transaction_name text NOT NULL DEFAULT '',
    trace_id         text NOT NULL DEFAULT '',
    started_at       timestamptz NOT NULL,
    duration_ms      double precision NOT NULL,
    samples          int NOT NULL,
    platform         text NOT NULL DEFAULT '',
    release          text NOT NULL DEFAULT '',
    environment      text NOT NULL DEFAULT '',
    sealed           boolean NOT NULL DEFAULT false,
    data             bytea NOT NULL,
    received_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, id)
);
CREATE INDEX profiles_org_started_idx ON profiles (org_id, started_at DESC);
CREATE INDEX profiles_org_tx_idx ON profiles (org_id, transaction_name, started_at DESC);
CREATE INDEX profiles_transaction_idx ON profiles (transaction_id);

CREATE TABLE profile_functions_daily (
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    transaction text NOT NULL,
    function    text NOT NULL,
    package     text NOT NULL,         -- module or file
    day         date NOT NULL,
    in_app      boolean NOT NULL DEFAULT false,
    self_ms     double precision NOT NULL,
    total_ms    double precision NOT NULL,
    profiles    bigint NOT NULL,       -- profiles the function appeared in
    worst_profile uuid,                -- the profile where it took the most time that day
    worst_ms    double precision NOT NULL DEFAULT 0,
    PRIMARY KEY (project_id, transaction, function, package, day)
);
CREATE INDEX profile_functions_org_day_idx ON profile_functions_daily (org_id, day);

ALTER TABLE profiles ENABLE ROW LEVEL SECURITY;
CREATE POLICY profiles_tenant ON profiles USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
ALTER TABLE profile_functions_daily ENABLE ROW LEVEL SECURITY;
CREATE POLICY profile_functions_daily_tenant ON profile_functions_daily USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON profiles, profile_functions_daily TO errorlens_app;
