-- A project's credited author: the team or person shown as its maker, apart from
-- the accounts that own it (an unclaimed mirror, or a project such as the Field
-- Kit that a team makes and staff publish).
ALTER TABLE projects ADD COLUMN author TEXT NOT NULL DEFAULT '';

UPDATE projects SET author = 'Bezgelor' WHERE id = 'bezgelor-field-kit' AND author = '';
