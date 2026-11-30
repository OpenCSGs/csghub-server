SET statement_timeout = 0;

--bun:split

DROP INDEX IF EXISTS idx_account_price_type_kind_resid_rule_status;

--bun:split

ALTER TABLE account_prices DROP COLUMN IF EXISTS time_rule_id;

--bun:split

DROP TABLE IF EXISTS account_price_time_rules;
