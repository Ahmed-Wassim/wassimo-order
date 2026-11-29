-- +goose Up
ALTER TABLE orders DROP CONSTRAINT IF EXISTS order_charge_snapshot_all_or_none;
ALTER TABLE orders DROP CONSTRAINT IF EXISTS orders_charge_amount_cents_check;
ALTER TABLE orders RENAME COLUMN charge_amount_cents TO charge_amount_minor;
ALTER TABLE orders
    ADD CONSTRAINT orders_charge_amount_minor_check CHECK (charge_amount_minor > 0);
ALTER TABLE orders ADD COLUMN exchange_rate_as_of TIMESTAMPTZ NULL;
ALTER TABLE orders
    ADD CONSTRAINT order_charge_snapshot_all_or_none CHECK (
        (charge_amount_minor IS NULL)
        = (charge_currency IS NULL AND exchange_rate_used IS NULL
           AND exchange_rate_source IS NULL AND exchange_rate_fetched_at IS NULL)
    );

-- +goose Down
ALTER TABLE orders DROP CONSTRAINT IF EXISTS order_charge_snapshot_all_or_none;
ALTER TABLE orders DROP CONSTRAINT IF EXISTS orders_charge_amount_minor_check;
ALTER TABLE orders DROP COLUMN IF EXISTS exchange_rate_as_of;
ALTER TABLE orders RENAME COLUMN charge_amount_minor TO charge_amount_cents;
ALTER TABLE orders
    ADD CONSTRAINT orders_charge_amount_cents_check CHECK (charge_amount_cents > 0);
ALTER TABLE orders
    ADD CONSTRAINT order_charge_snapshot_all_or_none CHECK (
        (charge_amount_cents IS NULL)
        = (charge_currency IS NULL AND exchange_rate_used IS NULL
           AND exchange_rate_source IS NULL AND exchange_rate_fetched_at IS NULL)
    );
