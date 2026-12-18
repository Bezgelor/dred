-- A handle is an account's name on the forge (spec 7): chosen once, unique,
-- never changed or reused. Empty until chosen.
ALTER TABLE users ADD COLUMN handle TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX users_handle ON users (handle) WHERE handle <> '';
