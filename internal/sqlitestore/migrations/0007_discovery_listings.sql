-- Discovery-only listings (spec 1.4.1): a native client mod DRED did not build
-- is listed with a link to its author's page, and nothing more.
ALTER TABLE projects ADD COLUMN discovery INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN external_url TEXT NOT NULL DEFAULT '';
