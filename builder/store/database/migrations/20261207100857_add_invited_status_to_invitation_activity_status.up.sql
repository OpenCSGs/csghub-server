SET statement_timeout = 0;

--bun:split

-- 'invited' marks an invitation row recorded at registration time before the
-- invitee becomes reward-eligible. It is intentionally excluded from reward
-- slot counting and the inviter reward sweep, which only consider 'pending'
-- and 'awarded'.
ALTER TYPE invitation_activity_status ADD VALUE IF NOT EXISTS 'invited';
