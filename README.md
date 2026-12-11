# wassimo-order

The order service owns order records and item snapshots.

## Layout

```
cmd/api/                        entry point: config, wiring, server lifecycle
internal/
  domain/
    order/                      Order, OrderItem, PaymentAttempt, statuses, errors, DeliveryAddress
    cart/                       Cart and CartLine types
    catalog/                    Item type
    currency/                   Rate type
    payment/                    PaymentModel, CreatePaymentRequest, and other gateway types
  port/                         outbound interfaces: CartReader, CatalogLookup, RateProvider, PaymentGateway
  clients/
    cart/                       HTTP adapter → CartReader
    catalog/                    HTTP adapter → CatalogLookup
    currency/                   HTTP adapter → RateProvider (+ Convert helper)
    payment/                    HTTP adapter → PaymentGateway
  store/order/                  Postgres: order CRUD, payment attempts, BeginTx
  service/
    order.go                    OrderService: checkout orchestration
    payment.go                  PaymentService: payment flow
    events.go                   EventConsumer: inbound payment event processing
    currency.go                 Convert helper used by OrderService
  messaging/
    consumer.go                 RabbitMQ consumer loop
    publisher.go                transactional outbox publisher
  events/                       event-type constants, payload types, DecodeEnvelope
  api/
    server.go                   Fiber app, route registration
    middleware.go               requireUser, requireRestaurant, requirePermission
    orders.go                   order handlers + failOrder
    payments.go                 payment handlers + failPayment
    restaurant.go               restaurant handlers
  config/                       environment loading
db/schema/                      Goose migrations (run `make migrate`)
```

## Order and payment flow

Creating an order reads the cart, verifies items against catalog, snapshots prices and an optional charge-currency conversion, then persists the order in a single transaction. Payment goes through `POST /orders/:id/pay`; the service creates a payment attempt, calls the payment gateway, and handles retries. Inbound `payment.succeeded` / `payment.failed` events arrive via RabbitMQ and are processed by `EventConsumer` with idempotency via `processed_events`.

## Restaurant workflow

Orders snapshot `restaurant_id` at checkout. The gateway forwards `X-Restaurant-Id` and `X-User-Permissions` headers; every `/restaurant/orders` route is scoped to that restaurant. The status machine is `paid → accepted|rejected → preparing → ready`. Each transition writes the new status and an `order.*` event to `order_outbox` atomically; the outbox publisher delivers them to `wassimo.events` with broker confirms.
