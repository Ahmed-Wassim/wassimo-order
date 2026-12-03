-- +goose Up
-- Transactional outbox for order workflow events. A status change and its
-- event row commit in the same transaction; the publisher drains this table.
CREATE TABLE IF NOT EXISTS order_outbox (
    id             BIGSERIAL PRIMARY KEY,
    event_id       UUID NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    event_type     TEXT NOT NULL,
    payload        JSONB NOT NULL,
    correlation_id TEXT NOT NULL,
    producer       TEXT NOT NULL DEFAULT 'wassimo-order',
    occurred_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    claimed_at     TIMESTAMPTZ NULL,
    published_at   TIMESTAMPTZ NULL,
    attempts       INTEGER NOT NULL DEFAULT 0,
    last_error     TEXT NULL
);
CREATE INDEX IF NOT EXISTS idx_order_outbox_unpublished
    ON order_outbox(id) WHERE published_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_order_outbox_unpublished;
DROP TABLE IF EXISTS order_outbox;
