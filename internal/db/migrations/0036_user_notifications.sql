-- Per-user email notifications about issues: assigned to me, comments and regressions on my issues.

CREATE TABLE user_notifications (
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    org_id      uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    assigned    boolean NOT NULL DEFAULT true,
    comments    boolean NOT NULL DEFAULT true,
    regressions boolean NOT NULL DEFAULT true,
    PRIMARY KEY (user_id, org_id)
);
ALTER TABLE user_notifications ENABLE ROW LEVEL SECURITY;
CREATE POLICY user_notifications_tenant ON user_notifications USING (org_id = app_org_id()) WITH CHECK (org_id = app_org_id());
GRANT SELECT, INSERT, UPDATE, DELETE ON user_notifications TO errorlens_app;

-- How far the notifier has read issue_activity (one row).
CREATE TABLE notification_cursor (
    id            int PRIMARY KEY CHECK (id = 1),
    last_activity bigint NOT NULL
);
INSERT INTO notification_cursor (id, last_activity) SELECT 1, COALESCE(max(id), 0) FROM issue_activity;
