-- GitHub webhooks for linked projects (decision 13): one shared secret per
-- project, and the account the imports it brings are published as.
CREATE TABLE project_hooks (
    project_id TEXT    PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    secret     TEXT    NOT NULL,
    created_by INTEGER NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL
);
