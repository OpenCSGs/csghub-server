SET statement_timeout = 0;

--bun:split

-- This migration only fills or inserts tag metadata. Rolling it back has no
-- benefit and can only cause damage: existing rows cannot be distinguished from
-- rows written here, and deleting them would drop the task tags used by repos.
-- Keep the up result; restore from a snapshot manually if a strict rollback is
-- required.
SELECT 1;
