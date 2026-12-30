CREATE TABLE addon_sync (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL DEFAULT 0,
    addons TEXT NOT NULL DEFAULT '{}',
    pairing TEXT UNIQUE,
    expires BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE sync_devices (
    token_hash TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES addon_sync(user_id) ON DELETE CASCADE
);
CREATE INDEX sync_devices_user ON sync_devices(user_id);
