-- Removing the identity column also removes its unique constraint.
ALTER TABLE roles DROP COLUMN uuid;
