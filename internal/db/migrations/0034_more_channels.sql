-- More alert destinations: Microsoft Teams, PagerDuty, Opsgenie, Telegram.
ALTER TABLE alert_channels DROP CONSTRAINT alert_channels_kind_check;
ALTER TABLE alert_channels ADD CONSTRAINT alert_channels_kind_check
    CHECK (kind IN ('email', 'slack', 'discord', 'webhook', 'teams', 'pagerduty', 'opsgenie', 'telegram'));
