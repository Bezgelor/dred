-- A project on the forge (spec 7.1, decision 13) keeps its source in a
-- repository there: org/name, empty for a linked or upload-only project.
ALTER TABLE projects ADD COLUMN forge_repo TEXT NOT NULL DEFAULT '';
