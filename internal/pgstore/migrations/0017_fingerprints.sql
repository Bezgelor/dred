-- Addon fingerprints (spec 6.1): every file of an addon release is listed in
-- release_files (path under the addons folder, SHA-256, size), and the release
-- carries the fingerprint of its folder, so the app can recognise an addon
-- installed by hand. Empty until computed.
ALTER TABLE releases ADD COLUMN folder_sha256 TEXT NOT NULL DEFAULT '';
CREATE INDEX releases_folder ON releases (folder_sha256);
