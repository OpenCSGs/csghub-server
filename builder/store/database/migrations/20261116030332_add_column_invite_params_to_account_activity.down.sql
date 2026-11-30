SET statement_timeout = 0;

--bun:split

-- Revert the inviter gift backfill before dropping its columns, only when it
-- still looks like the value this migration wrote.
UPDATE account_activities
SET voucher_token_value = 0,
    voucher_value = 9900
WHERE act_id = 1004
  AND voucher_token_value = 8000;

--bun:split

-- Revert the invitee gift backfill under the same condition.
UPDATE account_activities
SET voucher_token_value = 0,
    voucher_value = 9900
WHERE act_id = 1003
  AND voucher_token_value = 8000;

--bun:split

ALTER TABLE account_activities DROP COLUMN IF EXISTS csglite_month;

--bun:split

ALTER TABLE account_activities DROP COLUMN IF EXISTS max_rewards_count_per_user;

--bun:split

ALTER TABLE account_activities DROP COLUMN IF EXISTS reward_release_day;
