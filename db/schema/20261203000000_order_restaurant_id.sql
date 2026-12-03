-- +goose Up
-- Slice 5: the order row snapshots the restaurant the branch belongs to.
-- Nullable only so pre-Slice-5 rows survive the migration; every new checkout
-- writes it from catalog truth.
ALTER TABLE orders ADD COLUMN IF NOT EXISTS restaurant_id BIGINT NULL;
CREATE INDEX IF NOT EXISTS idx_orders_restaurant_status ON orders(restaurant_id, status);

-- +goose Down
DROP INDEX IF EXISTS idx_orders_restaurant_status;
ALTER TABLE orders DROP COLUMN IF EXISTS restaurant_id;
