-- Teams group members; with team project access on, members and viewers only see the projects of their
-- teams. That is enforced here, in row-level security: app.projects holds the allowed project ids for a
-- restricted request ('' = unrestricted), and a restrictive policy on every table with a project_id hides
-- the rest. Owners, admins, API tokens and background work run unrestricted.
ALTER TABLE organizations ADD COLUMN team_project_access boolean NOT NULL DEFAULT false;

CREATE TABLE teams (
    id         uuid PRIMARY KEY,
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    slug       text NOT NULL,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, slug)
);
CREATE TABLE team_members (
    team_id uuid NOT NULL REFERENCES teams (id) ON DELETE CASCADE,
    org_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (team_id, user_id)
);
CREATE INDEX team_members_user_idx ON team_members (user_id);
CREATE TABLE team_projects (
    team_id    uuid NOT NULL REFERENCES teams (id) ON DELETE CASCADE,
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    PRIMARY KEY (team_id, project_id)
);
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['teams', 'team_members', 'team_projects'] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY %I ON %I USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id())', t || '_tenant', t);
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %I TO errorlens_app', t);
    END LOOP;
END
$$;

-- NULL: unrestricted. Read once per statement (initplan) by the policies below.
CREATE FUNCTION app_projects() RETURNS uuid[] LANGUAGE sql STABLE AS
$$ SELECT CASE WHEN COALESCE(current_setting('app.projects', true), '') = '' THEN NULL
               ELSE string_to_array(substr(current_setting('app.projects', true), 3), ',')::uuid[] END $$;

CREATE POLICY projects_team_access ON projects AS RESTRICTIVE FOR SELECT
    USING ((SELECT app_projects()) IS NULL OR id = ANY ((SELECT app_projects())::uuid[]));
CREATE POLICY projects_team_access_upd ON projects AS RESTRICTIVE FOR UPDATE
    USING ((SELECT app_projects()) IS NULL OR id = ANY ((SELECT app_projects())::uuid[]));
CREATE POLICY projects_team_access_del ON projects AS RESTRICTIVE FOR DELETE
    USING ((SELECT app_projects()) IS NULL OR id = ANY ((SELECT app_projects())::uuid[]));

DO $$
DECLARE t text;
BEGIN
    FOR t IN
        SELECT c.relname FROM pg_class c
        JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
        JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'project_id' AND NOT a.attisdropped
        WHERE c.relkind IN ('r', 'p') AND c.relrowsecurity AND c.relname <> 'team_projects'
          AND NOT c.relispartition
    LOOP
        EXECUTE format('CREATE POLICY %I ON %I AS RESTRICTIVE FOR SELECT USING (project_id IS NULL OR (SELECT app_projects()) IS NULL OR project_id = ANY ((SELECT app_projects())::uuid[]))', t || '_team_sel', t);
        EXECUTE format('CREATE POLICY %I ON %I AS RESTRICTIVE FOR UPDATE USING (project_id IS NULL OR (SELECT app_projects()) IS NULL OR project_id = ANY ((SELECT app_projects())::uuid[]))', t || '_team_upd', t);
        EXECUTE format('CREATE POLICY %I ON %I AS RESTRICTIVE FOR DELETE USING (project_id IS NULL OR (SELECT app_projects()) IS NULL OR project_id = ANY ((SELECT app_projects())::uuid[]))', t || '_team_del', t);
    END LOOP;
END
$$;
