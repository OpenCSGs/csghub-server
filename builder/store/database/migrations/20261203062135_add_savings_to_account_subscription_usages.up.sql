-- used keeps its historical meaning, the amount a charge consumed from the
-- subscription; savings accumulates the amount the subscription price discount
-- granted. Recording them apart lets readers show consumption without
-- reporting the granted savings as consumed quota.
ALTER TABLE account_subscription_usages
ADD COLUMN IF NOT EXISTS savings DOUBLE PRECISION NOT NULL DEFAULT 0;
