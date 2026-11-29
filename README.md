# wassimo-order

The order service owns order records and item snapshots. Its main pieces are:

- `cmd/api`: configuration, dependency wiring, HTTP routes, and RabbitMQ startup.
- `internal/order`: order handlers, checkout coordination, persistence, and payment-event application.
- `internal/payment`, `internal/cart`, `internal/catalog`, and `internal/currency`: HTTP integrations and payment workflow.
- `db/schema`: Goose migrations. Run `make migrate` with `DATABASE_URL` set before starting a fresh database.

## Order and payment flow

Creating an order reads the user's cart, checks item availability and prices against catalog, calculates the total and optional charge-currency snapshot, then saves the order and lines in one database transaction. Payment starts through the order API and calls the payment service; payment events arrive through RabbitMQ and update the order.

Payment attempts are stored locally so a retry can reuse its payment-service idempotency key and a late event can be checked against the exact payment, reference, amount, and currency. Customer details are not stored with the attempt.

