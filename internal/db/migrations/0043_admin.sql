-- Instance admin panel: disabled accounts, suspended organizations and plans the operator defines.

ALTER TABLE users ADD COLUMN disabled_at timestamptz;
ALTER TABLE organizations ADD COLUMN suspended_at timestamptz,
                          ADD COLUMN suspended_reason text NOT NULL DEFAULT '';

-- Plans created in the admin panel, next to the built-in ones (free, self-hosted and the billing plans).
-- Global, like users: only instance administrators read or write them, through the system role.
CREATE TABLE plans (
    id                  text PRIMARY KEY CHECK (id ~ '^[a-z0-9][a-z0-9-]{0,39}$'),
    label               text NOT NULL CHECK (length(label) BETWEEN 1 AND 60),
    monthly_event_quota bigint CHECK (monthly_event_quota IS NULL OR monthly_event_quota >= 0), -- NULL = no limit
    note                text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
    created_at          timestamptz NOT NULL DEFAULT now()
);
