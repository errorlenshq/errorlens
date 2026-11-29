-- Per-issue counters, buffered.
--
-- Every event used to update its issue row (times_seen, last_seen, ...). That row has nine indexes and the
-- updated columns are indexed, so no update could be HOT: a busy issue piled up tens of thousands of dead
-- versions between autovacuum visits, and every new event had to step over them; events of one issue also
-- queued behind each other's row lock. Events now append a row here instead (no key, no index: inserts never
-- wait on each other), and a worker folds the rows into issues every second, one update per busy issue.
CREATE TABLE issue_pending (
    issue_id bigint NOT NULL, -- no foreign key: its KEY SHARE lock would contend on the hot issue row
    org_id   uuid NOT NULL,
    seen_at  timestamptz NOT NULL, -- the event's timestamp
    title    text NOT NULL,
    culprit  text NOT NULL,
    level    text NOT NULL,
    release  text NOT NULL DEFAULT ''
) WITH (
    autovacuum_vacuum_scale_factor = 0,
    autovacuum_vacuum_threshold = 1000,
    autovacuum_vacuum_insert_scale_factor = 0,
    autovacuum_vacuum_insert_threshold = 5000,
    autovacuum_vacuum_cost_delay = 0
);

ALTER TABLE issue_pending ENABLE ROW LEVEL SECURITY;
CREATE POLICY issue_pending_tenant ON issue_pending USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON issue_pending TO errorlens_app;
