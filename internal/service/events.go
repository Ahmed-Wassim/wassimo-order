package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	domorder "github.com/ahmed-wassim/wassimo-order/internal/domain/order"
	"github.com/ahmed-wassim/wassimo-order/internal/events"
	storeorder "github.com/ahmed-wassim/wassimo-order/internal/store/order"
)

type EventConsumer struct {
	store *storeorder.Store
}

func NewEventConsumer(store *storeorder.Store) *EventConsumer {
	return &EventConsumer{store: store}
}

func (e *EventConsumer) Consume(ctx context.Context, env events.Envelope) error {
	if !strings.HasPrefix(env.Payload.Reference, "order:") {
		return nil
	}
	switch env.EventType {
	case events.EventPaymentSucceeded:
		return e.consumePaymentSucceeded(ctx, env)
	case events.EventPaymentFailed:
		return e.consumePaymentFailed(ctx, env)
	default:
		return nil
	}
}

func (e *EventConsumer) withEvent(ctx context.Context, env events.Envelope, fn func(context.Context, pgx.Tx) error) error {
	tx, err := e.store.BeginTx(ctx)
	if err != nil {
		return domorder.ErrStoreDown
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx,
		`INSERT INTO processed_events (event_id) VALUES ($1) ON CONFLICT DO NOTHING`,
		env.EventID)
	if err != nil {
		return domorder.ErrStoreDown
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (e *EventConsumer) consumePaymentSucceeded(ctx context.Context, env events.Envelope) error {
	return e.withEvent(ctx, env, func(ctx context.Context, tx pgx.Tx) error {
		var attemptID, orderID, userID, restaurantID, totalCents int64
		var expectedAmount int64
		var expectedCurrency, expectedReference, currency string
		var status domorder.OrderStatus
		err := tx.QueryRow(ctx, `SELECT a.id, a.order_id, a.amount_minor, a.currency,
			a.payment_reference, o.status, o.user_id, COALESCE(o.restaurant_id,0), o.total_cents, o.currency
			FROM order_payment_attempts a
			JOIN orders o ON o.id=a.order_id WHERE a.payment_id::text=$1 FOR UPDATE OF o`,
			env.Payload.PaymentID).Scan(&attemptID, &orderID, &expectedAmount,
			&expectedCurrency, &expectedReference, &status, &userID, &restaurantID, &totalCents, &currency)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: payment %s is not linked to an order", domorder.ErrPaymentEventMismatch, env.Payload.PaymentID)
		}
		if err != nil {
			return domorder.ErrStoreDown
		}
		if !paymentSuccessMatches(env, domorder.PaymentAttempt{
			PaymentID: &env.Payload.PaymentID, Reference: expectedReference,
			AmountMinor: expectedAmount, Currency: expectedCurrency,
		}) {
			return fmt.Errorf("%w: payment %s event does not match attempt %d", domorder.ErrPaymentEventMismatch, env.Payload.PaymentID, attemptID)
		}
		if _, err := tx.Exec(ctx, `UPDATE order_payment_attempts SET status=$1, updated_at=NOW() WHERE id=$2`, domorder.PaymentSucceeded, attemptID); err != nil {
			return domorder.ErrStoreDown
		}

		var paidAt time.Time
		err = tx.QueryRow(ctx,
			`UPDATE orders SET status=$1, paid_at=NOW(), payment_id=$2, updated_at=NOW()
			 WHERE id=$3 AND status=$4
			 RETURNING paid_at`,
			domorder.OrderPaid, env.Payload.PaymentID, orderID, domorder.OrderPending).Scan(&paidAt)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			log.Printf("events: event %s: order %d status '%s' refuses '%s' — attempt recorded",
				env.EventID, orderID, status, domorder.OrderPaid)
		case err != nil:
			return domorder.ErrStoreDown
		default:
			return enqueueOrderPaid(ctx, tx, orderID, userID, restaurantID, totalCents, currency, paidAt)
		}
		return nil
	})
}

func enqueueOrderPaid(ctx context.Context, tx pgx.Tx, orderID, userID, restaurantID, totalCents int64, currency string, paidAt time.Time) error {
	payload, err := json.Marshal(events.OrderPaidPayload{
		OrderID:      orderID,
		UserID:       userID,
		RestaurantID: restaurantID,
		Status:       string(domorder.OrderPaid),
		TotalCents:   totalCents,
		Currency:     currency,
		PaidAt:       paidAt.UTC(),
	})
	if err != nil {
		return fmt.Errorf("encode order.paid: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO order_outbox (event_type, payload, correlation_id)
		 VALUES ($1, $2, $3)`,
		events.EventOrderPaid, payload, fmt.Sprintf("order:%d", orderID),
	); err != nil {
		return fmt.Errorf("write order.paid: %w", err)
	}
	return nil
}

func paymentSuccessMatches(env events.Envelope, attempt domorder.PaymentAttempt) bool {
	return env.EventType == events.EventPaymentSucceeded &&
		env.Payload.PaymentID != "" && attempt.PaymentID != nil &&
		env.Payload.PaymentID == *attempt.PaymentID &&
		env.Payload.Reference == attempt.Reference &&
		env.Payload.AmountMinor == attempt.AmountMinor &&
		strings.EqualFold(env.Payload.Currency, attempt.Currency)
}

func (e *EventConsumer) consumePaymentFailed(ctx context.Context, env events.Envelope) error {
	return e.withEvent(ctx, env, func(ctx context.Context, tx pgx.Tx) error {
		var attemptID, orderID int64
		var reference string
		var status domorder.PaymentStatus
		err := tx.QueryRow(ctx, `SELECT a.id, a.order_id, a.payment_reference, a.status
			FROM order_payment_attempts a WHERE a.payment_id::text=$1 FOR UPDATE`,
			env.Payload.PaymentID).Scan(&attemptID, &orderID, &reference, &status)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && reference != env.Payload.Reference) {
			return fmt.Errorf("%w: failed payment %s does not match an order attempt", domorder.ErrPaymentEventMismatch, env.Payload.PaymentID)
		}
		if err != nil {
			return domorder.ErrStoreDown
		}
		if status != domorder.PaymentSucceeded {
			if _, err := tx.Exec(ctx, `UPDATE order_payment_attempts SET status=$1, updated_at=NOW() WHERE id=$2`, domorder.PaymentFailed, attemptID); err != nil {
				return domorder.ErrStoreDown
			}
		}
		log.Printf("events: payment.failed event %s for order %d reason=%q",
			env.EventID, orderID, env.Payload.ReasonCode)
		return nil
	})
}
