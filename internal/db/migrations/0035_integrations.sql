-- Issue-tracker integrations (GitHub, GitLab, Jira, Linear) and the external issues linked to ErrorLens issues.

CREATE TABLE integrations (
    id         uuid PRIMARY KEY,
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('github', 'gitlab', 'jira', 'linear')),
    name       text NOT NULL,
    config     jsonb NOT NULL DEFAULT '{}', -- repository, base URL, project key, team: never the token
    secret     bytea NOT NULL,              -- the API token, encrypted with the organization's key when configured
    sealed     boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE integrations ENABLE ROW LEVEL SECURITY;
CREATE POLICY integrations_tenant ON integrations USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON integrations TO errorlens_app;

CREATE TABLE issue_links (
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    issue_id    bigint NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    kind        text NOT NULL,
    external_id text NOT NULL DEFAULT '',
    url         text NOT NULL,
    title       text NOT NULL DEFAULT '',
    created_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (issue_id, url)
);
ALTER TABLE issue_links ENABLE ROW LEVEL SECURITY;
CREATE POLICY issue_links_tenant ON issue_links USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON issue_links TO errorlens_app;
