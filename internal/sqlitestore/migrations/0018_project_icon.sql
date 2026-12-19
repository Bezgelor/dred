-- A project's picture (spec 3.2): the SHA-256 of a square PNG in the blob
-- store, made from what its owner uploaded; empty when it has none.
ALTER TABLE projects ADD COLUMN icon TEXT NOT NULL DEFAULT '';
