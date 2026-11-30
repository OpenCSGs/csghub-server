SET statement_timeout = 0;

--bun:split

-- A reusable time window (e.g. "off-peak 22:00-08:00") that model API prices
-- can be bound to. weekdays is a bitmask (bit0 = Sunday ... bit6 = Saturday);
-- start_minute is inclusive and end_minute exclusive, in minutes of the local
-- day of timezone (empty = application timezone). end_minute < start_minute
-- means the window crosses midnight and belongs to the weekday it starts on.
CREATE TABLE IF NOT EXISTS account_price_time_rules (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    timezone VARCHAR(64) NOT NULL DEFAULT '',
    weekdays SMALLINT NOT NULL DEFAULT 127,
    start_minute SMALLINT NOT NULL DEFAULT 0,
    end_minute SMALLINT NOT NULL DEFAULT 0,
    priority INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    CONSTRAINT chk_account_price_time_rules_weekdays CHECK (weekdays BETWEEN 1 AND 127),
    CONSTRAINT chk_account_price_time_rules_start CHECK (start_minute BETWEEN 0 AND 1439),
    CONSTRAINT chk_account_price_time_rules_end CHECK (end_minute BETWEEN 0 AND 1440),
    CONSTRAINT chk_account_price_time_rules_window CHECK (start_minute <> end_minute)
);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS idx_account_price_time_rules_name ON account_price_time_rules (name);

--bun:split

-- 0 = base price (no time window); >0 references account_price_time_rules.id.
ALTER TABLE account_prices ADD COLUMN IF NOT EXISTS time_rule_id BIGINT NOT NULL DEFAULT 0;

--bun:split

CREATE INDEX IF NOT EXISTS idx_account_price_type_kind_resid_rule_status ON account_prices (sku_type, sku_kind, resource_id, time_rule_id, sku_status);
