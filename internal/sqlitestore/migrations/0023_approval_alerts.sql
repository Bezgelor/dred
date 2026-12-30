-- Only future moderation decisions should post approval notices.
ALTER TABLE releases ADD COLUMN approval_alert_pending INTEGER NOT NULL DEFAULT 0;
