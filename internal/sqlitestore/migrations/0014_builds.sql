-- Builds on the forge's runners (spec 7): one per signed tag of a project on
-- the forge. The job authenticates with a one-time token (only its hash is
-- kept), fetches the tagged source from DRED and sends the result back.
CREATE TABLE builds (
    id            INTEGER PRIMARY KEY,
    project_id    TEXT    NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    tag           TEXT    NOT NULL,
    commit_sha    TEXT    NOT NULL,
    version       TEXT    NOT NULL,
    actor_id      INTEGER NOT NULL,
    token_hash    TEXT    NOT NULL,
    state         TEXT    NOT NULL,
    message       TEXT    NOT NULL DEFAULT '',
    run_id        INTEGER NOT NULL DEFAULT 0,
    source_sha256 TEXT    NOT NULL DEFAULT '',
    log_sha256    TEXT    NOT NULL DEFAULT '',
    release_id    INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    finished_at   INTEGER NOT NULL DEFAULT 0,
    UNIQUE (project_id, tag)
);
CREATE INDEX builds_project ON builds (project_id, created_at);
