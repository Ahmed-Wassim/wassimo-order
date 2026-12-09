# wassimo-order

The order service owns order records and item snapshots. Its main pieces are:

- `cmd/api`: configuration loading, dependency wiring, HTTP server lifecycle, and RabbitMQ worker startup.
- `internal/httpapi`: HTTP routes and handlers.
- `internal/app`: order and payment workflows; `internal/order`: order types,
  errors, persistence, and payment-event application.
- `internal/payment`, `internal/cart`, `internal/catalog`, and `internal/currency`: HTTP integrations and rate lookup.
- `internal/config`: environment loading and startup validation.
- `db/schema`: Goose migrations. Run `make migrate` with `DATABASE_URL` set before starting a fresh database.

## Order and payment flow

Creating an order reads the user's cart, checks item availability and prices against catalog, calculates the total and optional charge-currency snapshot, then saves the order and lines in one database transaction. Payment starts through the order API and calls the payment service; payment events arrive through RabbitMQ and update the order.

Payment attempts are stored locally so a retry can reuse its payment-service idempotency key and a late event can be checked against the exact payment, reference, amount, and currency. Customer details are not stored with the attempt.

## Restaurant workflow

Orders snapshot `restaurant_id` from catalog at checkout. A restaurant user's
JWT carries a `restaurant_id` claim; the gateway turns it into
`X-Restaurant-Id`, and every `/restaurant/orders*` read/write is scoped to it.
The status machine is `paid → accepted|rejected → preparing → ready`, gated by
`orders.accept/reject/prepare/ready`. Each restaurant transition writes the
status and its `order.*` event to `order_outbox` in one transaction; a
background publisher sends them to `wassimo.events` with publisher confirms
and retries. The contract is `steps/restaurant/00-contract/CONTRACT.md`.

