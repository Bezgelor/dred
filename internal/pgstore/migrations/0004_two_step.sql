-- 2-step verification (spec 3.1): an authenticator secret per account, its
-- one-time recovery codes (only their SHA-256), and sessions that wait for the
-- second step. confirmed_at 0: enrolment begun, not yet on.
CREATE TABLE two_step (
    user_id      BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    secret       TEXT    NOT NULL,
    created_at   BIGINT  NOT NULL,
    confirmed_at BIGINT  NOT NULL DEFAULT 0,
    last_step    BIGINT  NOT NULL DEFAULT 0
);

CREATE TABLE recovery_codes (
    user_id   BIGINT  NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash TEXT    NOT NULL,
    PRIMARY KEY (user_id, code_hash)
);

ALTER TABLE sessions ADD COLUMN pending BIGINT NOT NULL DEFAULT 0;
