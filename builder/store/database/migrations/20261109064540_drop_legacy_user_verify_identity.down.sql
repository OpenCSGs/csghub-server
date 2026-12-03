-- Restore the previous schema. The deleted identity values cannot be recovered.
ALTER TABLE user_verifies
    ADD COLUMN IF NOT EXISTS real_name VARCHAR NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS id_number_encrypted TEXT;
