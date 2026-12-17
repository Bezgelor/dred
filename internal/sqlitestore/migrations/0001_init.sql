-- DRED schema, version 1: accounts, roles, sessions, catalogue, downloads, audit.
-- Times are Unix seconds (UTC). Written to port to PostgreSQL with type changes only.

CREATE TABLE users (
    id           INTEGER PRIMARY KEY,
    display_name TEXT    NOT NULL,
    email        TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    banned       INTEGER NOT NULL DEFAULT 0
);

-- An account is keyed on provider plus subject; email is recorded, never matched.
CREATE TABLE identities (
    provider       TEXT    NOT NULL,
    subject        TEXT    NOT NULL,
    user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email          TEXT    NOT NULL DEFAULT '',
    email_verified INTEGER NOT NULL DEFAULT 0,
    created_at     INTEGER NOT NULL,
    PRIMARY KEY (provider, subject)
);
CREATE INDEX identities_user ON identities(user_id);

-- Local password accounts: subject of the "local" provider.
CREATE TABLE local_passwords (
    subject TEXT PRIMARY KEY,
    hash    TEXT NOT NULL
);

CREATE TABLE roles (
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT    NOT NULL,
    granted_by INTEGER NOT NULL DEFAULT 0,
    granted_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, role)
);

CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX sessions_expiry ON sessions(expires_at);

CREATE TABLE login_states (
    state        TEXT PRIMARY KEY,
    provider     TEXT    NOT NULL,
    nonce        TEXT    NOT NULL,
    verifier     TEXT    NOT NULL,
    return_to    TEXT    NOT NULL DEFAULT '',
    link_user_id INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
);

CREATE TABLE projects (
    id          TEXT PRIMARY KEY,
    kind        TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    summary     TEXT    NOT NULL DEFAULT '',
    description TEXT    NOT NULL DEFAULT '',
    license     TEXT    NOT NULL,
    source_url  TEXT    NOT NULL DEFAULT '',
    issues_url  TEXT    NOT NULL DEFAULT '',
    discord_url TEXT    NOT NULL DEFAULT '',
    state       TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE project_categories (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    category   TEXT NOT NULL,
    PRIMARY KEY (project_id, category)
);

CREATE TABLE project_owners (
    project_id TEXT    NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    PRIMARY KEY (project_id, user_id)
);
CREATE INDEX project_owners_user ON project_owners(user_id);

CREATE TABLE releases (
    id               INTEGER PRIMARY KEY,
    project_id       TEXT    NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    major            INTEGER NOT NULL,
    minor            INTEGER NOT NULL,
    patch            INTEGER NOT NULL,
    channel          TEXT    NOT NULL,
    api_versions     TEXT    NOT NULL DEFAULT '',  -- comma separated
    bezgelor         TEXT    NOT NULL DEFAULT '',
    changelog        TEXT    NOT NULL DEFAULT '',
    file_sha256      TEXT    NOT NULL,
    file_size        INTEGER NOT NULL,
    file_name        TEXT    NOT NULL,
    state            TEXT    NOT NULL,
    withdrawn_reason TEXT    NOT NULL DEFAULT '',
    uploaded_by      INTEGER NOT NULL,
    upload_addr      TEXT    NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    published_at     INTEGER NOT NULL DEFAULT 0,
    UNIQUE (project_id, major, minor, patch)
);

CREATE TABLE release_dependencies (
    release_id    INTEGER NOT NULL REFERENCES releases(id) ON DELETE CASCADE,
    dep_project   TEXT    NOT NULL,
    dep_version   TEXT    NOT NULL,
    dep_type      TEXT    NOT NULL,
    PRIMARY KEY (release_id, dep_project)
);
CREATE INDEX release_dependencies_dep ON release_dependencies(dep_project);

-- A count per release per day; no record of who downloaded.
CREATE TABLE download_counts (
    release_id INTEGER NOT NULL REFERENCES releases(id) ON DELETE CASCADE,
    day        TEXT    NOT NULL,  -- YYYY-MM-DD, UTC
    count      INTEGER NOT NULL,
    PRIMARY KEY (release_id, day)
);

CREATE TABLE audit_log (
    id       INTEGER PRIMARY KEY,
    at       INTEGER NOT NULL,
    actor_id INTEGER NOT NULL,
    action   TEXT    NOT NULL,
    target   TEXT    NOT NULL DEFAULT '',
    detail   TEXT    NOT NULL DEFAULT '',
    addr     TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX audit_log_at ON audit_log(at);
