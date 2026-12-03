-- Release health. SDKs report sessions (one per app run or page load) with a status; from them come
-- crash-free sessions and users per release and how widely each release is adopted.

-- Hourly totals per release and environment.
CREATE TABLE release_sessions (
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    release     text NOT NULL,
    environment text NOT NULL,
    hour        timestamptz NOT NULL,
    started     bigint NOT NULL DEFAULT 0,   -- sessions that began in this hour
    errored     bigint NOT NULL DEFAULT 0,   -- sessions that had at least one error (crashed ones included)
    crashed     bigint NOT NULL DEFAULT 0,   -- sessions that ended in an unhandled error
    abnormal    bigint NOT NULL DEFAULT 0,   -- sessions that ended without a clean exit (app killed, hung)
    PRIMARY KEY (project_id, release, environment, hour)
);
CREATE INDEX release_sessions_hour_idx ON release_sessions (project_id, hour);
ALTER TABLE release_sessions ENABLE ROW LEVEL SECURITY;
CREATE POLICY release_sessions_tenant ON release_sessions USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON release_sessions TO errorlens_app;

-- Each user (the SDK's distinct id, stored only as a hash) seen per release and environment.
CREATE TABLE release_users (
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    release     text NOT NULL,
    environment text NOT NULL,
    user_hash   bytea NOT NULL,
    first_seen  timestamptz NOT NULL,
    last_seen   timestamptz NOT NULL,
    crashed     boolean NOT NULL DEFAULT false,
    PRIMARY KEY (project_id, release, environment, user_hash)
);
CREATE INDEX release_users_seen_idx ON release_users (project_id, last_seen);
ALTER TABLE release_users ENABLE ROW LEVEL SECURITY;
CREATE POLICY release_users_tenant ON release_users USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON release_users TO errorlens_app;

-- What has already been counted for a session still in progress, so that its repeated updates (and SDK
-- retries) count it once. Kept for two days.
CREATE TABLE release_session_state (
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    sid        text NOT NULL,
    errored    boolean NOT NULL DEFAULT false,
    ended      boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, sid)
);
CREATE INDEX release_session_state_updated_idx ON release_session_state (updated_at);
ALTER TABLE release_session_state ENABLE ROW LEVEL SECURITY;
CREATE POLICY release_session_state_tenant ON release_session_state USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON release_session_state TO errorlens_app;
