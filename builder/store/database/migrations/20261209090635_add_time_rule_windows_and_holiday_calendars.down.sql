SET statement_timeout = 0;

--bun:split

-- Rolling back drops every window beyond the first of each rule: the legacy
-- start_minute/end_minute columns keep only the first window.
DROP TABLE IF EXISTS account_holiday_calendars;

--bun:split

ALTER TABLE account_price_time_rules
    DROP COLUMN IF EXISTS holiday_region,
    DROP COLUMN IF EXISTS exclude_holidays;

--bun:split

DROP TABLE IF EXISTS account_price_time_rule_windows;
