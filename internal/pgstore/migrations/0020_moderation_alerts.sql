-- Store delivery times so a restart does not repeat private Discord alerts.
ALTER TABLE releases ADD COLUMN review_alert_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE builds ADD COLUMN failure_alert_at BIGINT NOT NULL DEFAULT 0;
-- Existing holds still need a review. Do not replay historical build failures.
UPDATE builds SET failure_alert_at = 1 WHERE state = 'failed';
