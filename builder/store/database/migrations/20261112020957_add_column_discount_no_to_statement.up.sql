SET statement_timeout = 0;

--bun:split

ALTER TABLE account_statements ADD COLUMN IF NOT EXISTS discount_no VARCHAR(255);

--bun:split

-- The SaaS history archive copies account_statements row-by-row into this
-- partitioned twin with a positional INSERT, so the twin must carry the new
-- column too or every backfill fails. The table only exists in SaaS;
-- ALTER TABLE IF EXISTS keeps this migration harmless elsewhere.
ALTER TABLE IF EXISTS account_statements_partitioned ADD COLUMN IF NOT EXISTS discount_no VARCHAR(255);

--bun:split

ALTER TABLE account_bills ADD COLUMN IF NOT EXISTS regular_value DOUBLE PRECISION NOT NULL DEFAULT 0;
