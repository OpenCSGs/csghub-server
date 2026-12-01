SET statement_timeout = 0;

--bun:split

-- ON CONFLICT DO NOTHING cannot tell the rows inserted here from pre-existing
-- rows with the same name, and DELETE would remove those rows in a standard
-- down flow even if this migration never touched them. Keeping both rows has no
-- side effect: when no engine image contains the matching substring the tag is
-- not attached to any repository.
SELECT 1;
