-- Owners can require two-factor authentication for everyone in their organization.
ALTER TABLE organizations ADD COLUMN require_2fa boolean NOT NULL DEFAULT false;

-- Devices a user has signed in from (a hash of browser and network), to email them about new ones.
-- Only the system role reads it.
CREATE TABLE known_devices (
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    fingerprint text NOT NULL,
    first_seen  timestamptz NOT NULL DEFAULT now(),
    last_seen   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, fingerprint)
);
