-- Per-issue facets: which environments and releases an issue has appeared in, and which users it affected.
--
-- Searching "environment:production" or "release:2.4.1" over events would read every event of every candidate
-- issue; these small tables answer it with one index lookup per issue. Processing adds a row the first time an
-- issue meets a value (ON CONFLICT DO NOTHING: existing rows are never rewritten, so busy issues don't queue
-- behind a row lock).

CREATE TABLE issue_environments (
    org_id      uuid NOT NULL,
    issue_id    bigint NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    environment text NOT NULL,
    PRIMARY KEY (issue_id, environment)
);
CREATE INDEX issue_environments_org_idx ON issue_environments (org_id, environment);

CREATE TABLE issue_releases (
    org_id   uuid NOT NULL,
    issue_id bigint NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    release  text NOT NULL,
    PRIMARY KEY (issue_id, release)
);
CREATE INDEX issue_releases_org_idx ON issue_releases (org_id, release);

-- user_key: the hash process.UserKey makes from the user's id, email, username or IP; never the value itself
CREATE TABLE issue_users (
    org_id   uuid NOT NULL,
    issue_id bigint NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    user_key text NOT NULL,
    PRIMARY KEY (issue_id, user_key)
);

ALTER TABLE issue_environments ENABLE ROW LEVEL SECURITY;
ALTER TABLE issue_releases ENABLE ROW LEVEL SECURITY;
ALTER TABLE issue_users ENABLE ROW LEVEL SECURITY;
CREATE POLICY issue_environments_tenant ON issue_environments USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
CREATE POLICY issue_releases_tenant ON issue_releases USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
CREATE POLICY issue_users_tenant ON issue_users USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON issue_environments, issue_releases, issue_users TO errorlens_app;

-- Users affected, kept on the issue so lists can sort and filter by it. Folded in by the flusher like times_seen.
ALTER TABLE issues ADD COLUMN user_count bigint NOT NULL DEFAULT 0;
ALTER TABLE issue_pending ADD COLUMN new_user boolean NOT NULL DEFAULT false;

-- Fill them from the events already stored.
INSERT INTO issue_environments (org_id, issue_id, environment)
SELECT DISTINCT org_id, issue_id, environment FROM events WHERE environment <> ''
ON CONFLICT DO NOTHING;
INSERT INTO issue_releases (org_id, issue_id, release)
SELECT DISTINCT org_id, issue_id, release FROM events WHERE release <> ''
ON CONFLICT DO NOTHING;
INSERT INTO issue_users (org_id, issue_id, user_key)
SELECT DISTINCT org_id, issue_id, user_key FROM events WHERE user_key IS NOT NULL AND user_key <> ''
ON CONFLICT DO NOTHING;
UPDATE issues i SET user_count = u.n FROM (SELECT issue_id, count(*) AS n FROM issue_users GROUP BY issue_id) u
WHERE i.id = u.issue_id;
