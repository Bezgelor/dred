-- Open uploads (spec 3.3, 3.4): why a release is held for a person to look at,
-- and the upload terms an account has accepted.
ALTER TABLE releases ADD COLUMN hold_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN terms_version TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN terms_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX releases_state ON releases (state, created_at);
