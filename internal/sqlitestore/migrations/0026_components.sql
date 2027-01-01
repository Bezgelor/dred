-- Component releases still use the native build, review and signature pipeline.
CREATE TABLE native_components (
    project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    rules TEXT NOT NULL
);
CREATE TABLE component_offers (
    parent_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    component_id TEXT NOT NULL REFERENCES native_components(project_id) ON DELETE CASCADE,
    windows INTEGER NOT NULL,
    linux INTEGER NOT NULL,
    preselected INTEGER NOT NULL,
    description TEXT NOT NULL,
    PRIMARY KEY(parent_id, component_id),
    CHECK (parent_id <> component_id)
);
