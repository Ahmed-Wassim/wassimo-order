package order

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ahmed-wassim/wassimo-order/internal/events"
)

func (s *Store) ConsumePaymentEvent(ctx context.Context, env events.Envelope) error {
	switch env.EventType {
	case events.EventPaymentSucceeded:
		return s.consumePaymentSucceeded(ctx, env)
	case events.EventPaymentFailed:
		return s.consumePaymentFailed(ctx, env)
	default:
		return nil
	}
}

func (s *Store) consumePaymentSucceeded(ctx context.Context, env events.Envelope) error {
	if !strings.HasPrefix(env.Payload.Reference, "order:") {
		return nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ErrStoreDown
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx,
		`INSERT INTO processed_events (event_id) VALUES ($1) ON CONFLICT DO NOTHING`,
		env.EventID)
	if err != nil {
		return ErrStoreDown
	}
	if tag.RowsAffected() == 0 {
		return nil
	}

	var attemptID, orderID int64
	var expectedAmount int64
	var expectedCurrency, expectedReference string
	var status OrderStatus
	err = tx.QueryRow(ctx, `SELECT a.id, a.order_id, a.amount_minor, a.currency,
		a.payment_reference, o.status FROM order_payment_attempts a
		JOIN orders o ON o.id=a.order_id WHERE a.payment_id::text=$1 FOR UPDATE OF o`,
		env.Payload.PaymentID).Scan(&attemptID, &orderID, &expectedAmount,
		&expectedCurrency, &expectedReference, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: payment %s is not linked to an order", ErrPaymentEventMismatch, env.Payload.PaymentID)
	}
	if err != nil {
		return ErrStoreDown
	}
	if !paymentSuccessMatches(env, PaymentAttempt{
		PaymentID: &env.Payload.PaymentID, Reference: expectedReference,
		AmountMinor: expectedAmount, Currency: expectedCurrency,
	}) {
		return fmt.Errorf("%w: payment %s event does not match attempt %d", ErrPaymentEventMismatch, env.Payload.PaymentID, attemptID)
	}
	if _, err := tx.Exec(ctx, `UPDATE order_payment_attempts SET status=$1, updated_at=NOW() WHERE id=$2`, PaymentSucceeded, attemptID); err != nil {
		return ErrStoreDown
	}

	tag, err = tx.Exec(ctx,
		`UPDATE orders SET status=$1, paid_at=NOW(), payment_id=$2, updated_at=NOW()
		 WHERE id=$3 AND status=$4`, OrderPaid, env.Payload.PaymentID, orderID, OrderPending)
	if err != nil {
		return ErrStoreDown
	}
	if tag.RowsAffected() == 0 {
		log.Printf("events: event %s: order %d status '%s' refuses '%s' — attempt recorded",
			env.EventID, orderID, status, OrderPaid)
	}

	return tx.Commit(ctx)
}

func paymentSuccessMatches(env events.Envelope, attempt PaymentAttempt) bool {
	return env.EventType == events.EventPaymentSucceeded &&
		env.Payload.PaymentID != "" && attempt.PaymentID != nil &&
		env.Payload.PaymentID == *attempt.PaymentID &&
		env.Payload.Reference == attempt.Reference &&
		env.Payload.AmountMinor == attempt.AmountMinor &&
		strings.EqualFold(env.Payload.Currency, attempt.Currency)
}

func (s *Store) consumePaymentFailed(ctx context.Context, env events.Envelope) error {
	if !strings.HasPrefix(env.Payload.Reference, "order:") {
		return nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ErrStoreDown
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx,
		`INSERT INTO processed_events (event_id) VALUES ($1) ON CONFLICT DO NOTHING`,
		env.EventID)
	if err != nil {
		return ErrStoreDown
	}
	if tag.RowsAffected() == 0 {
		return nil
	}

	var attemptID int64
	var orderID int64
	var reference string
	var status PaymentStatus
	err = tx.QueryRow(ctx, `SELECT a.id, a.order_id, a.payment_reference, a.status
		FROM order_payment_attempts a WHERE a.payment_id::text=$1 FOR UPDATE`,
		env.Payload.PaymentID).Scan(&attemptID, &orderID, &reference, &status)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && reference != env.Payload.Reference) {
		return fmt.Errorf("%w: failed payment %s does not match an order attempt", ErrPaymentEventMismatch, env.Payload.PaymentID)
	}
	if err != nil {
		return ErrStoreDown
	}
	if status != PaymentSucceeded {
		if _, err := tx.Exec(ctx, `UPDATE order_payment_attempts SET status=$1, updated_at=NOW() WHERE id=$2`, PaymentFailed, attemptID); err != nil {
			return ErrStoreDown
		}
	}
	log.Printf("events: payment.failed event %s for order %d reason=%q",
		env.EventID, orderID, env.Payload.ReasonCode)

	return tx.Commit(ctx)
}
