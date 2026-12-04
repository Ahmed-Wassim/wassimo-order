-- +goose Up
ALTER TABLE orders ADD COLUMN IF NOT EXISTS delivery_address JSONB NULL;

-- +goose Down
ALTER TABLE orders DROP COLUMN IF EXISTS delivery_address;
