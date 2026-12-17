-- Project names are unique ignoring case and spacing. The store writes the key
-- (catalog.NameKey); this backfill matches it.
ALTER TABLE projects ADD COLUMN name_key TEXT NOT NULL DEFAULT '';

UPDATE projects SET name_key = lower(btrim(regexp_replace(name, '\s+', ' ', 'g')));

CREATE UNIQUE INDEX projects_name_key ON projects (name_key);
