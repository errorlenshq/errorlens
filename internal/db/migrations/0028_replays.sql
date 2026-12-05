-- Session replays: a recording of what a visitor saw (rrweb DOM events, masked in the browser), in
-- segments. Segment data is encrypted like attachments when a key is configured.

CREATE TABLE replays (
    id           uuid NOT NULL,
    org_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id   uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    started_at   timestamptz NOT NULL,
    finished_at  timestamptz NOT NULL,
    segments     int NOT NULL DEFAULT 0,
    bytes        bigint NOT NULL DEFAULT 0,
    urls         text[] NOT NULL DEFAULT '{}',
    error_ids    text[] NOT NULL DEFAULT '{}',
    trace_ids    text[] NOT NULL DEFAULT '{}',
    release      text NOT NULL DEFAULT '',
    environment  text NOT NULL DEFAULT '',
    user_id      text NOT NULL DEFAULT '',
    user_email   text NOT NULL DEFAULT '',
    user_ip      text NOT NULL DEFAULT '',
    browser      text NOT NULL DEFAULT '',
    os           text NOT NULL DEFAULT '',
    device       text NOT NULL DEFAULT '',
    replay_type  text NOT NULL DEFAULT 'session',
    PRIMARY KEY (project_id, id)
);
CREATE INDEX replays_org_started_idx ON replays (org_id, started_at DESC);
CREATE INDEX replays_error_ids_idx ON replays USING gin (error_ids);

CREATE TABLE replay_segments (
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    replay_id   uuid NOT NULL,
    segment_id  int NOT NULL,
    sealed      boolean NOT NULL DEFAULT false,
    data        bytea NOT NULL,
    size        int NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, replay_id, segment_id)
);

ALTER TABLE replays ENABLE ROW LEVEL SECURITY;
CREATE POLICY replays_tenant ON replays USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
ALTER TABLE replay_segments ENABLE ROW LEVEL SECURITY;
CREATE POLICY replay_segments_tenant ON replay_segments USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON replays, replay_segments TO errorlens_app;

-- Projects can turn replay storage off.
ALTER TABLE projects ADD COLUMN store_replays boolean NOT NULL DEFAULT true;
