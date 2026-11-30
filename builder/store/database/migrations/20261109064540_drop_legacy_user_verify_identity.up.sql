-- Remove the retired identity text columns without changing the verification hash.
ALTER TABLE user_verifies
    DROP COLUMN IF EXISTS real_name,
    DROP COLUMN IF EXISTS id_number_encrypted;
