-- Project screenshots (spec 3.2): re-encoded on upload to PNG or JPEG, which
-- strips their metadata, and kept in the blob store under their SHA-256.
CREATE TABLE screenshots (
    id          INTEGER PRIMARY KEY,
    project_id  TEXT    NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    sha256      TEXT    NOT NULL,
    ext         TEXT    NOT NULL,
    width       INTEGER NOT NULL,
    height      INTEGER NOT NULL,
    caption     TEXT    NOT NULL DEFAULT '',
    created_by  INTEGER NOT NULL,
    created_at  INTEGER NOT NULL
);
CREATE INDEX screenshots_project ON screenshots (project_id, id);
