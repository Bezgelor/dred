-- Reports and takedown claims (spec 3.7). Open until a moderator closes them
-- with a note. A claim's claimant and contact are for staff only.
CREATE TABLE reports (
    id          INTEGER PRIMARY KEY,
    project_id  TEXT    NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    version     TEXT    NOT NULL DEFAULT '',
    kind        TEXT    NOT NULL,
    detail      TEXT    NOT NULL DEFAULT '',
    claimant    TEXT    NOT NULL DEFAULT '',
    contact     TEXT    NOT NULL DEFAULT '',
    reporter_id INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    resolution  TEXT    NOT NULL DEFAULT '',
    resolved_by INTEGER NOT NULL DEFAULT 0,
    resolved_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX reports_open ON reports (resolved_at, created_at);
