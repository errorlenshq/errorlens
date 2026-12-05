-- Commits and deploys: repositories an organization links, the commits that went into each release, where
-- releases were deployed, and code mappings from stack-frame paths to files in a repository (source links).

CREATE TABLE repositories (
    id         uuid PRIMARY KEY,
    org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name       text NOT NULL,              -- e.g. acme/web, as sent with commits
    url        text NOT NULL DEFAULT '',   -- https://github.com/acme/web
    provider   text NOT NULL DEFAULT 'other' CHECK (provider IN ('github', 'gitlab', 'bitbucket', 'other')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);
ALTER TABLE repositories ENABLE ROW LEVEL SECURITY;
CREATE POLICY repositories_tenant ON repositories USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON repositories TO errorlens_app;

CREATE TABLE release_commits (
    org_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id   uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    release      text NOT NULL,
    sha          text NOT NULL,
    position     int NOT NULL,               -- 0: newest
    repository   uuid REFERENCES repositories (id) ON DELETE SET NULL,
    message      text NOT NULL DEFAULT '',
    author_name  text NOT NULL DEFAULT '',
    author_email text NOT NULL DEFAULT '',
    committed_at timestamptz,
    files        text[] NOT NULL DEFAULT '{}', -- changed paths
    PRIMARY KEY (project_id, release, sha)
);
CREATE INDEX release_commits_org_idx ON release_commits (org_id, project_id, committed_at DESC);
ALTER TABLE release_commits ENABLE ROW LEVEL SECURITY;
CREATE POLICY release_commits_tenant ON release_commits USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON release_commits TO errorlens_app;

CREATE TABLE deploys (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    release     text NOT NULL,
    environment text NOT NULL,
    name        text NOT NULL DEFAULT '',
    url         text NOT NULL DEFAULT '',
    started_at  timestamptz,
    finished_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deploys_project_idx ON deploys (project_id, release, finished_at DESC);
CREATE INDEX deploys_org_idx ON deploys (org_id, finished_at DESC);
ALTER TABLE deploys ENABLE ROW LEVEL SECURITY;
CREATE POLICY deploys_tenant ON deploys USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, DELETE ON deploys TO errorlens_app;

CREATE TABLE code_mappings (
    id          uuid PRIMARY KEY,
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    repository  uuid NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    stack_root  text NOT NULL DEFAULT '',  -- prefix of frame paths, e.g. /app/ or webpack:///./src/
    source_root text NOT NULL DEFAULT '',  -- where those files are in the repository, e.g. src/
    branch      text NOT NULL DEFAULT 'main',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX code_mappings_project_idx ON code_mappings (project_id);
ALTER TABLE code_mappings ENABLE ROW LEVEL SECURITY;
CREATE POLICY code_mappings_tenant ON code_mappings USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON code_mappings TO errorlens_app;
