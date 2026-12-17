-- Project-scoped upload tokens (spec 3.3): shown once, kept as a hash, limited
-- to one project, revocable. Uploads with one are published as the account
-- that made it.
CREATE TABLE project_tokens (
    id           INTEGER PRIMARY KEY,
    project_id   TEXT    NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name         TEXT    NOT NULL,
    token_hash   TEXT    NOT NULL UNIQUE,
    created_by   INTEGER NOT NULL REFERENCES users(id),
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER NOT NULL DEFAULT 0,
    revoked_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX project_tokens_project ON project_tokens (project_id);
