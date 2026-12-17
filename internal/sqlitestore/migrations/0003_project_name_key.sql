-- Project names are unique ignoring case and spacing. The store writes the key
-- (catalog.NameKey); this backfill is the ASCII approximation SQLite can do.
ALTER TABLE projects ADD COLUMN name_key TEXT NOT NULL DEFAULT '';

UPDATE projects SET name_key = lower(trim(name));

CREATE UNIQUE INDEX projects_name_key ON projects (name_key);
