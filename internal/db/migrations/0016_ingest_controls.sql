-- Abuse and noise controls at ingest.

-- Per-key rate limit: at most rate_limit_count events per rate_limit_window seconds (both NULL: none).
ALTER TABLE project_keys
    ADD COLUMN rate_limit_count  integer CHECK (rate_limit_count > 0),
    ADD COLUMN rate_limit_window integer CHECK (rate_limit_window BETWEEN 1 AND 86400),
    ADD CONSTRAINT project_keys_rate_limit_pair CHECK ((rate_limit_count IS NULL) = (rate_limit_window IS NULL));

-- Inbound filters: error events matching these are dropped before storage and don't count against quota.
ALTER TABLE projects
    ADD COLUMN filter_browser_extensions boolean NOT NULL DEFAULT false,
    ADD COLUMN filter_localhost          boolean NOT NULL DEFAULT false,
    ADD COLUMN filter_web_crawlers       boolean NOT NULL DEFAULT false,
    ADD COLUMN filter_error_messages     text[]  NOT NULL DEFAULT '{}',
    ADD COLUMN filter_releases           text[]  NOT NULL DEFAULT '{}';

-- Spike protection: organizations with a quota drop a sudden flood instead of spending the month in an hour.
ALTER TABLE organizations ADD COLUMN spike_protection boolean NOT NULL DEFAULT true;

ALTER TABLE usage_daily ADD COLUMN events_filtered bigint NOT NULL DEFAULT 0;
