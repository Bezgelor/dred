-- An upstream package must stay hidden as a component even if its owner
-- changes the settings during import or after review.
ALTER TABLE releases ADD COLUMN upstream_component TEXT REFERENCES native_components(project_id);
ALTER TABLE releases ADD COLUMN upstream_package TEXT NOT NULL DEFAULT '';
