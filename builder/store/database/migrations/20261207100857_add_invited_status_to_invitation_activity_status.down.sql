SET statement_timeout = 0;

--bun:split

-- PostgreSQL cannot drop a single enum value without rewriting the type and
-- every dependent column, so the 'invited' value itself stays in place, the
-- same precedent as 'expired'/'limit_reached'/'no_activity'.
--
-- Rows recorded as 'invited' must still be removed on rollback: pre-upgrade
-- code cannot interpret the status. Its resume path treats any existing row as
-- a recorded reward, granting the invitee reward without ever activating the
-- inviter side, and its inviter sweep only reads 'pending', so these rows
-- would silently lose the inviter reward and counters. Deleting them restores
-- the pre-upgrade baseline (no row); the old code recreates a reward row if
-- the invitee later becomes eligible. Counters were never incremented for an
-- unactivated row, so no counter repair is needed.
DELETE FROM invitation_activities WHERE inviter_status = 'invited';
