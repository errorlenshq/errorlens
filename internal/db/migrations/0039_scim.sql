-- SCIM 2.0 provisioning: an identity provider adds and removes an organization's members with a bearer
-- token (stored hashed). New people are invited by email, never attached to an account directly.
ALTER TABLE organizations ADD COLUMN scim_token_hash bytea UNIQUE;

CREATE TABLE scim_users (
    id           uuid PRIMARY KEY,
    org_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    email        text NOT NULL,
    external_id  text NOT NULL DEFAULT '',
    display_name text NOT NULL DEFAULT '',
    active       boolean NOT NULL DEFAULT true,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX scim_users_email_key ON scim_users (org_id, lower(email));
ALTER TABLE scim_users ENABLE ROW LEVEL SECURITY;
CREATE POLICY scim_users_tenant ON scim_users USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON scim_users TO errorlens_app;

-- Leaving an organization also leaves its teams.
CREATE FUNCTION leave_teams() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM team_members WHERE org_id = OLD.org_id AND user_id = OLD.user_id;
    RETURN OLD;
END
$$;
CREATE TRIGGER memberships_leave_teams AFTER DELETE ON memberships FOR EACH ROW EXECUTE FUNCTION leave_teams();
