-- +goose Up
CREATE TABLE order_payment_attempts (
    id BIGSERIAL PRIMARY KEY,
    order_id BIGINT NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    attempt_no INTEGER NOT NULL CHECK (attempt_no > 0),
    payment_id UUID NULL UNIQUE,
    idempotency_key TEXT NOT NULL UNIQUE,
    payment_reference TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    currency TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN
      ('creating','created','processing','succeeded','failed','expired','unknown')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (order_id, attempt_no)
);
CREATE INDEX order_payment_attempts_order_id ON order_payment_attempts(order_id);

-- +goose Down
DROP TABLE IF EXISTS order_payment_attempts;
