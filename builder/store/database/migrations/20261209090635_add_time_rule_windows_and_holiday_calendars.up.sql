SET statement_timeout = 0;

--bun:split

-- Windows of a time rule. Every window shares the rule's weekday mask; the
-- legacy start_minute/end_minute columns of account_price_time_rules mirror
-- the first window.
CREATE TABLE IF NOT EXISTS account_price_time_rule_windows (
    id BIGSERIAL PRIMARY KEY,
    rule_id BIGINT NOT NULL REFERENCES account_price_time_rules(id) ON DELETE CASCADE,
    start_minute SMALLINT NOT NULL,
    end_minute SMALLINT NOT NULL,
    CONSTRAINT chk_account_price_time_rule_windows_start CHECK (start_minute BETWEEN 0 AND 1439),
    CONSTRAINT chk_account_price_time_rule_windows_end CHECK (end_minute BETWEEN 0 AND 1440),
    CONSTRAINT chk_account_price_time_rule_windows_span CHECK (start_minute <> end_minute)
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_account_price_time_rule_windows_rule_id ON account_price_time_rule_windows (rule_id);

--bun:split

INSERT INTO account_price_time_rule_windows (rule_id, start_minute, end_minute)
SELECT r.id, r.start_minute, r.end_minute
FROM account_price_time_rules r
WHERE NOT EXISTS (SELECT 1 FROM account_price_time_rule_windows w WHERE w.rule_id = r.id);

--bun:split

ALTER TABLE account_price_time_rules
    ADD COLUMN IF NOT EXISTS exclude_holidays BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS holiday_region VARCHAR(32) NOT NULL DEFAULT '';

--bun:split

-- Public holidays per region. Rows are maintained per year by administrators.
CREATE TABLE IF NOT EXISTS account_holiday_calendars (
    id BIGSERIAL PRIMARY KEY,
    region VARCHAR(32) NOT NULL,
    holiday_date DATE NOT NULL,
    name VARCHAR(128) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    CONSTRAINT uq_account_holiday_calendars_region_date UNIQUE (region, holiday_date)
);
