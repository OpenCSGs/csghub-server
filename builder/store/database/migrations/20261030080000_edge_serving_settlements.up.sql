SET statement_timeout = 0;

--bun:split

-- An owner is paid month by month: an administrator transfers a closed
-- month's earnings outside the platform and records it here. Amounts are
-- whole cents frozen when the month is marked. A mark made in error is
-- revoked, not deleted, so every change stays on record.
CREATE TABLE IF NOT EXISTS edge_serving_settlements (
    id BIGSERIAL PRIMARY KEY,
    owner_uuid VARCHAR(64) NOT NULL,
    owner_username VARCHAR(255) NOT NULL DEFAULT '',
    month CHAR(7) NOT NULL,
    requests BIGINT NOT NULL DEFAULT 0,
    amount BIGINT NOT NULL DEFAULT 0,
    owner_amount BIGINT NOT NULL,
    platform_amount BIGINT NOT NULL DEFAULT 0,
    currency VARCHAR(16) NOT NULL DEFAULT 'CNY',
    status VARCHAR(20) NOT NULL DEFAULT 'settled',
    reference VARCHAR(255) NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',
    settled_by_uuid VARCHAR(64) NOT NULL DEFAULT '',
    settled_by_username VARCHAR(255) NOT NULL DEFAULT '',
    settled_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    revoked_by_uuid VARCHAR(64) NOT NULL DEFAULT '',
    revoked_by_username VARCHAR(255) NOT NULL DEFAULT '',
    revoked_at TIMESTAMPTZ DEFAULT NULL,
    revoke_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
);

--bun:split

-- A month is settled at most once at a time.
CREATE UNIQUE INDEX IF NOT EXISTS idx_edge_serving_settlements_active
    ON edge_serving_settlements (owner_uuid, month) WHERE status = 'settled';

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_serving_settlements_month
    ON edge_serving_settlements (month);

--bun:split

-- Where each owner asks to be paid; read by administrators when settling.
CREATE TABLE IF NOT EXISTS edge_serving_payees (
    owner_uuid VARCHAR(64) PRIMARY KEY,
    payee_note TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
);
