-- Linked projects (decision 13): the GitHub repository a project's releases
-- come from, and for each release the page it was imported from.
ALTER TABLE projects ADD COLUMN repo TEXT NOT NULL DEFAULT '';
ALTER TABLE releases ADD COLUMN source_url TEXT NOT NULL DEFAULT '';
