-- Signed release records (spec 3.5): the key that signed a published release
-- and its Ed25519 signature, in hex. Empty on a DRED that has no signer.
ALTER TABLE releases ADD COLUMN key_id TEXT NOT NULL DEFAULT '';
ALTER TABLE releases ADD COLUMN signature TEXT NOT NULL DEFAULT '';
