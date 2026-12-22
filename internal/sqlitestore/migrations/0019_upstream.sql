-- GitHub observations are separate from DRED releases and their signatures.
CREATE TABLE upstream_checks (
    project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    repo TEXT NOT NULL,
    checked_at BIGINT NOT NULL,
    tag TEXT NOT NULL,
    problem TEXT NOT NULL,
    fingerprints TEXT NOT NULL
);
