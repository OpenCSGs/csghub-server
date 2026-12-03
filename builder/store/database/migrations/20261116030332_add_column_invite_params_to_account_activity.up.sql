SET statement_timeout = 0;

--bun:split

ALTER TABLE account_activities ADD COLUMN IF NOT EXISTS csglite_month   INT NOT NULL DEFAULT 0;

--bun:split

ALTER TABLE account_activities ADD COLUMN IF NOT EXISTS max_rewards_count_per_user INT NOT NULL DEFAULT 0;

--bun:split

ALTER TABLE account_activities ADD COLUMN IF NOT EXISTS reward_release_day   INT NOT NULL DEFAULT 0;

--bun:split

-- The inviter gift now follows the activity configuration, so keep the reward
-- existing deployments grant today as data: one 80 CNY (8000 cents) token
-- voucher plus one CSGLite month, both valid for 90 days. Deployments that
-- already configured the inviter activity (1004) are left untouched.
UPDATE account_activities
SET voucher_token_value  = 8000,
    csglite_month        = 1,
    valid_duration_month = 3,
    voucher_value       = 8000,
    valid_duration      = CASE WHEN valid_duration <= 0 THEN 7776000 ELSE valid_duration END
WHERE act_id = 1004
  AND voucher_token_value = 0
  AND voucher_compute_value = 0
  AND csglite_month = 0;

--bun:split

-- The invitee gift follows its own activity (1003) configuration too, so keep
-- the 99 CNY (9900 cents) reward existing deployments grant today as one token
-- voucher valid for the configured 90 days. Without this backfill the invitee
-- activity would configure no gift and every invitee award would be refused.
UPDATE account_activities
SET voucher_token_value  = 8000,
    csglite_month        = 1,
    valid_duration_month = 3,
    voucher_value       = 8000,
    valid_duration      = CASE WHEN valid_duration <= 0 THEN 7776000 ELSE valid_duration END
WHERE act_id = 1003
  AND voucher_token_value = 0
  AND voucher_compute_value = 0
  AND csglite_month = 0;
