package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/ahmed-wassim/wassimo-order/internal/domain/order"
)

func (s *Store) PreparePaymentAttempt(ctx context.Context, userID, orderID int64, requestHash string) (*order.PaymentAttempt, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, order.ErrStoreDown
	}
	defer tx.Rollback(ctx)

	var status order.OrderStatus
	var currency string
	var amount int64
	err = tx.QueryRow(ctx, `SELECT status, COALESCE(charge_amount_minor,total_cents),
		COALESCE(charge_currency,currency) FROM orders
		WHERE id=$1 AND user_id=$2 FOR UPDATE`, orderID, userID).Scan(&status, &amount, &currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, order.ErrNoOrder
	}
	if err != nil {
		return nil, order.ErrStoreDown
	}
	if status != order.OrderPending {
		return nil, order.ErrBadMove
	}

	var attempt order.PaymentAttempt
	var paymentID sql.NullString
	err = tx.QueryRow(ctx, `SELECT id, order_id, attempt_no, payment_id::text,
		idempotency_key, payment_reference, request_hash, amount_minor, currency, status
		FROM order_payment_attempts
		WHERE order_id=$1 ORDER BY attempt_no DESC LIMIT 1`, orderID).Scan(
		&attempt.ID, &attempt.OrderID, &attempt.AttemptNo, &paymentID,
		&attempt.IdempotencyKey, &attempt.Reference, &attempt.RequestHash,
		&attempt.AmountMinor, &attempt.Currency, &attempt.Status)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, order.ErrStoreDown
	}
	if err == nil && attempt.Status != order.PaymentFailed && attempt.Status != order.PaymentExpired {
		if paymentID.Valid {
			attempt.PaymentID = &paymentID.String
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, order.ErrStoreDown
		}
		return &attempt, nil
	}

	next := 1
	if err == nil {
		next = attempt.AttemptNo + 1
	}
	key := fmt.Sprintf("order-pay-%d-%d", orderID, next)
	reference := fmt.Sprintf("order:%d:attempt:%d", orderID, next)
	err = tx.QueryRow(ctx, `INSERT INTO order_payment_attempts
		(order_id, attempt_no, idempotency_key, payment_reference, request_hash,
		 amount_minor, currency, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING id, order_id, attempt_no, idempotency_key, payment_reference,
			request_hash, amount_minor, currency, status`,
		orderID, next, key, reference, requestHash, amount, currency, order.PaymentCreating).Scan(
		&attempt.ID, &attempt.OrderID, &attempt.AttemptNo,
		&attempt.IdempotencyKey, &attempt.Reference, &attempt.RequestHash,
		&attempt.AmountMinor, &attempt.Currency, &attempt.Status)
	if err != nil {
		return nil, order.ErrStoreDown
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, order.ErrStoreDown
	}
	return &attempt, nil
}

func (s *Store) LinkPaymentAttempt(ctx context.Context, userID, orderID, attemptID int64, paymentID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return order.ErrStoreDown
	}
	defer tx.Rollback(ctx)
	var found int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM orders WHERE id=$1 AND user_id=$2 FOR UPDATE`,
		orderID, userID).Scan(&found); errors.Is(err, pgx.ErrNoRows) {
		return order.ErrNoOrder
	} else if err != nil {
		return order.ErrStoreDown
	}
	tag, err := tx.Exec(ctx, `UPDATE order_payment_attempts a
		SET payment_id=$1, status=$2, updated_at=NOW()
		FROM orders o WHERE a.id=$3 AND a.order_id=$4 AND o.id=a.order_id
		AND o.user_id=$5 AND (a.payment_id IS NULL OR a.payment_id=$1::uuid)`,
		paymentID, order.PaymentCreated, attemptID, orderID, userID)
	if err != nil {
		return order.ErrStoreDown
	}
	if tag.RowsAffected() != 1 {
		return order.ErrPaymentAttemptConflict
	}
	if _, err := tx.Exec(ctx, `UPDATE orders o SET payment_id=$1, updated_at=NOW()
		WHERE o.id=$2 AND o.user_id=$3 AND NOT EXISTS (
			SELECT 1 FROM order_payment_attempts newer
			WHERE newer.order_id=o.id AND newer.attempt_no >
				(SELECT attempt.attempt_no FROM order_payment_attempts attempt WHERE attempt.id=$4)
		)`, paymentID, orderID, userID, attemptID); err != nil {
		return order.ErrStoreDown
	}
	if err := tx.Commit(ctx); err != nil {
		return order.ErrStoreDown
	}
	return nil
}

func (s *Store) UpdatePaymentAttemptStatus(ctx context.Context, attemptID int64, status order.PaymentStatus) error {
	switch status {
	case order.PaymentCreating, order.PaymentCreated, order.PaymentProcessing, order.PaymentSucceeded,
		order.PaymentFailed, order.PaymentExpired, order.PaymentUnknown:
	default:
		return fmt.Errorf("invalid payment attempt status %q", status)
	}
	tag, err := s.pool.Exec(ctx, `UPDATE order_payment_attempts
		SET status=$1, updated_at=NOW() WHERE id=$2`, status, attemptID)
	if err != nil {
		return order.ErrStoreDown
	}
	if tag.RowsAffected() == 0 {
		return order.ErrPaymentAttemptConflict
	}
	return nil
}
