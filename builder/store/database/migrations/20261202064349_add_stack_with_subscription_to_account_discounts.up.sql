ALTER TABLE account_discounts
ADD COLUMN IF NOT EXISTS stack_with_subscription boolean NOT NULL DEFAULT false;
