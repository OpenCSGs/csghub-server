-- Each role definition gets its own identity, including existing roles and future same-code replacements.
ALTER TABLE roles ADD COLUMN uuid UUID NOT NULL DEFAULT gen_random_uuid() UNIQUE;
