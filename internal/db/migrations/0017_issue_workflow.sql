-- Issue workflow: assignees, priority, archive conditions, resolve-in-next-release, merging, activity,
-- comments, saved views, ownership and grouping rules, users affected.

ALTER TABLE issues
    ADD COLUMN assignee_id             uuid REFERENCES users (id) ON DELETE SET NULL,
    ADD COLUMN priority                text NOT NULL DEFAULT 'medium' CHECK (priority IN ('high', 'medium', 'low')),
    -- archived ("ignored") issues come back when one of these is met; all NULL/false: archived for good
    ADD COLUMN ignore_until            timestamptz,
    ADD COLUMN ignore_until_times_seen bigint,
    ADD COLUMN ignore_until_escalating boolean NOT NULL DEFAULT false,
    ADD COLUMN ignore_baseline_hourly  double precision, -- events/hour over the 7 days before archiving
    ADD COLUMN ignored_at              timestamptz,      -- when it was archived
    ADD COLUMN ignored_times_seen      bigint,           -- its event count then
    -- resolved "in the next release": events from this release don't reopen the issue, newer ones do
    ADD COLUMN resolved_in_release     text,
    -- merged into another issue: this row stays so its fingerprint keeps routing to the target
    ADD COLUMN merged_into             bigint REFERENCES issues (id) ON DELETE CASCADE;
ALTER TABLE issues DROP CONSTRAINT issues_status_check;
ALTER TABLE issues ADD CONSTRAINT issues_status_check CHECK (status IN ('unresolved', 'resolved', 'ignored', 'merged'));
CREATE INDEX issues_assignee_idx ON issues (assignee_id) WHERE assignee_id IS NOT NULL;
CREATE INDEX issues_ignore_until_idx ON issues (ignore_until) WHERE status = 'ignored' AND ignore_until IS NOT NULL;

-- Per event: the fingerprint (to unmerge) and a hash identifying the affected user (users affected).
ALTER TABLE events ADD COLUMN fingerprint text, ADD COLUMN user_key text;

CREATE TABLE issue_activity (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    issue_id   bigint NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    kind       text NOT NULL, -- comment, status, assigned, priority, regression, unarchived, merged, unmerged, ...
    user_id    uuid REFERENCES users (id) ON DELETE SET NULL, -- NULL: ErrorLens did it
    data       jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    edited_at  timestamptz
);
CREATE INDEX issue_activity_issue_idx ON issue_activity (issue_id, id);
ALTER TABLE issue_activity ENABLE ROW LEVEL SECURITY;
CREATE POLICY issue_activity_tenant ON issue_activity USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());

CREATE TABLE saved_searches (
    id         uuid PRIMARY KEY,
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id    uuid REFERENCES users (id) ON DELETE CASCADE, -- NULL: shared with the organization
    name       text NOT NULL,
    query      text NOT NULL,
    sort       text NOT NULL DEFAULT 'last_seen',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX saved_searches_org_idx ON saved_searches (org_id);
ALTER TABLE saved_searches ENABLE ROW LEVEL SECURITY;
CREATE POLICY saved_searches_tenant ON saved_searches USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());

ALTER TABLE projects
    ADD COLUMN ownership_rules text NOT NULL DEFAULT '',
    ADD COLUMN grouping_rules  text NOT NULL DEFAULT '';

GRANT SELECT, INSERT, UPDATE, DELETE ON issue_activity, saved_searches TO errorlens_app;
