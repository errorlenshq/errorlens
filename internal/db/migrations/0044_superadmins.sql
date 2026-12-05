-- Accounts for the operator's private panel (part of the website, not this server). Separate from ErrorLens
-- users, so a leaked dashboard login can never reach it. Every sign-in needs a password and an authenticator code.
CREATE TABLE superadmins (
    id             uuid PRIMARY KEY,
    email          text NOT NULL,
    password_hash  text NOT NULL,                -- argon2id, same format as users.password_hash
    totp_secret    bytea NOT NULL,               -- AES-256-GCM sealed with the panel's secret
    totp_last_step bigint NOT NULL DEFAULT 0,    -- a code is accepted once
    disabled_at    timestamptz,
    last_login_at  timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX superadmins_email_key ON superadmins (lower(email));

CREATE TABLE superadmin_sessions (
    token_hash   bytea PRIMARY KEY,               -- SHA-256 of the cookie value
    admin_id     uuid NOT NULL REFERENCES superadmins (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    ip           text NOT NULL DEFAULT '',
    user_agent   text NOT NULL DEFAULT ''
);
CREATE INDEX superadmin_sessions_admin_idx ON superadmin_sessions (admin_id);
-- Not granted to errorlens_app: the ErrorLens server never reads these.
