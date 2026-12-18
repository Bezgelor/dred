-- Native client mods built by DRED (spec 1.4). A moderator sets a project's
-- build: one of DRED's recipes, the client build it targets, and the files it
-- installs (a path in the built tree, and the name it takes in the client
-- folder, one per line as "from -> to").
CREATE TABLE native_builds (
    project_id   TEXT    PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    recipe       TEXT    NOT NULL,
    client_build BIGINT NOT NULL,
    files        TEXT    NOT NULL,
    updated_by   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL
);

-- What a native release installs: every file, its name in the client folder,
-- its SHA-256 and size (spec 1.4, rule 4).
CREATE TABLE release_files (
    release_id   BIGINT NOT NULL REFERENCES releases(id) ON DELETE CASCADE,
    name         TEXT    NOT NULL,
    sha256       TEXT    NOT NULL,
    size         BIGINT NOT NULL,
    PRIMARY KEY (release_id, name)
);

ALTER TABLE releases ADD COLUMN client_build BIGINT NOT NULL DEFAULT 0;
