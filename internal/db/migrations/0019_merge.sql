-- Merging and unmerging issues moves events between issues. The app may change only that column: event
-- contents stay append-only.
GRANT UPDATE (issue_id) ON events TO errorlens_app;

-- Unmerge finds an issue's events by their fingerprint.
CREATE INDEX events_issue_fingerprint_idx ON events (issue_id, fingerprint) WHERE fingerprint IS NOT NULL;

-- The issues merged into one (their merged_into), to list and unmerge them.
CREATE INDEX issues_merged_into_idx ON issues (merged_into) WHERE merged_into IS NOT NULL;
