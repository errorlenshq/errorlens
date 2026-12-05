-- Public status pages built from uptime monitors, and service level objectives with error budgets.
CREATE TABLE status_pages (
    id          uuid PRIMARY KEY,
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    slug        text NOT NULL UNIQUE, -- public: /status/<slug>
    title       text NOT NULL,
    monitor_ids uuid[] NOT NULL DEFAULT '{}',
    published   boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE slos (
    id           uuid PRIMARY KEY,
    org_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id   uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name         text NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('availability', 'latency')),
    target       double precision NOT NULL CHECK (target > 0 AND target < 100),
    window_days  int NOT NULL CHECK (window_days IN (7, 14, 28, 30, 90)),
    threshold_ms double precision NOT NULL DEFAULT 0, -- latency: a good transaction is at most this
    transaction  text NOT NULL DEFAULT '',            -- '' = every transaction of the project
    created_at   timestamptz NOT NULL DEFAULT now()
);
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['status_pages', 'slos'] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY %I ON %I USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id())', t || '_tenant', t);
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %I TO errorlens_app', t);
    END LOOP;
END
$$;
CREATE POLICY slos_team_sel ON slos AS RESTRICTIVE FOR SELECT
    USING ((SELECT app_projects()) IS NULL OR project_id = ANY ((SELECT app_projects())::uuid[]));
