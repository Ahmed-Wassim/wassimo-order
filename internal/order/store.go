package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func allowed(from, next OrderStatus) bool {
	return from == OrderPending && next == OrderCancelled
}

func (s *Store) Create(ctx context.Context, in CreateInput) (*Order, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, ErrStoreDown
	}
	defer tx.Rollback(ctx)
	var orderID int64
	err = tx.QueryRow(ctx,
		`INSERT INTO orders (user_id, branch_id, restaurant_id, status, total_cents, currency,
		                     idempotency_key, charge_currency, charge_amount_minor,
		                     exchange_rate_used, exchange_rate_source, exchange_rate_fetched_at,
		                     exchange_rate_as_of)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id`,
		in.UserID, in.BranchID, in.RestaurantID, OrderPending, in.Total, in.Currency, in.IdempotencyKey,
		in.ChargeCurrency, in.ChargeAmountMinor, in.ExchangeRateUsed, in.ExchangeRateSource,
		in.ExchangeRateFetchedAt, in.ExchangeRateAsOf,
	).Scan(&orderID)
	if err != nil {
		if isDuplicateKey(err) {
			return s.replayOrConflict(ctx, in)
		}
		return nil, fmt.Errorf("insert order: %w", err)
	}
	for _, l := range in.Items {
		if _, err := tx.Exec(ctx,
			`INSERT INTO order_items (order_id, catalog_item_id, name, price_cents, currency, qty)
			 VALUES ($1,$2,$3,$4,$5,$6)`,
			orderID, l.CatalogItemID, l.Name, l.PriceCents, l.Currency, l.Qty,
		); err != nil {
			return nil, fmt.Errorf("insert line: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, ErrStoreDown
	}
	return s.Get(ctx, in.UserID, orderID)
}

func isDuplicateKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *Store) replayOrConflict(ctx context.Context, in CreateInput) (*Order, error) {
	original, err := s.getByKey(ctx, in.UserID, in.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	charge := in.Currency
	if in.ChargeCurrency != nil {
		charge = *in.ChargeCurrency
	}
	if sameItems(original, in) && original.chargedCurrency() == charge {
		return original, nil
	}
	return nil, ErrKeyConflict
}

func (s *Store) Transition(ctx context.Context, orderID, userID int64, next OrderStatus) (*Order, error) {
	var current OrderStatus
	err := s.pool.QueryRow(ctx,
		`SELECT status FROM orders WHERE id=$1 AND user_id=$2`, orderID, userID,
	).Scan(&current)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoOrder
		}
		return nil, fmt.Errorf("read status: %w", err)
	}
	if !allowed(current, next) {
		return nil, ErrBadMove
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE orders SET status=$1, updated_at=NOW() WHERE id=$2`, next, orderID,
	); err != nil {
		return nil, fmt.Errorf("move order: %w", err)
	}
	return s.Get(ctx, userID, orderID)
}

func scanSnapshot(o *Order, chargeCurrency sql.NullString, amountMinor sql.NullInt64,
	rate sql.NullString, source sql.NullString, fetched, asOf sql.NullTime) {
	if chargeCurrency.Valid {
		o.ChargeCurrency = &chargeCurrency.String
		o.ChargeAmountMinor = &amountMinor.Int64
		o.ExchangeRateUsed = &rate.String
		o.ExchangeRateSource = &source.String
		o.ExchangeRateFetchedAt = &fetched.Time
		if asOf.Valid {
			o.ExchangeRateAsOf = &asOf.Time
		}
	}
}

func (s *Store) Get(ctx context.Context, userID, orderID int64) (*Order, error) {
	return s.getByID(ctx, orderID, &userID, nil)
}

// getByID is the one read path for an order. Exactly one scope is supplied:
// a customer owner (userID) or a restaurant scope (restaurantID). Keeping the
// scope in the WHERE clause makes foreign ids unenumerable, like cart lines.
func (s *Store) getByID(ctx context.Context, orderID int64, userID, restaurantID *int64) (*Order, error) {
	query := `SELECT id, user_id, branch_id, COALESCE(restaurant_id,0), status, total_cents, currency,
	                 charge_currency, charge_amount_minor, exchange_rate_used, exchange_rate_source,
	                 exchange_rate_fetched_at, exchange_rate_as_of,
	                 paid_at, payment_id
	          FROM orders WHERE id=$1`
	args := []any{orderID}
	if userID != nil {
		query += ` AND user_id=$2`
		args = append(args, *userID)
	}
	if restaurantID != nil {
		query += ` AND COALESCE(restaurant_id,0)=$2`
		args = append(args, *restaurantID)
	}

	var o Order
	var chargeCurrency sql.NullString
	var amountMinor sql.NullInt64
	var rate, source sql.NullString
	var fetched, asOf, paidAt sql.NullTime
	var paymentID sql.NullString
	err := s.pool.QueryRow(ctx, query, args...).Scan(
		&o.ID, &o.UserID, &o.BranchID, &o.RestaurantID, &o.Status, &o.Total, &o.Currency,
		&chargeCurrency, &amountMinor, &rate, &source, &fetched, &asOf, &paidAt, &paymentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoOrder
		}
		return nil, fmt.Errorf("get order: %w", err)
	}
	scanSnapshot(&o, chargeCurrency, amountMinor, rate, source, fetched, asOf)
	if paidAt.Valid {
		o.PaidAt = &paidAt.Time
	}
	if paymentID.Valid {
		o.PaymentID = &paymentID.String
	}

	rows, err := s.pool.Query(ctx,
		`SELECT catalog_item_id, name, price_cents, currency, qty
		 FROM order_items WHERE order_id=$1 ORDER BY id`, orderID,
	)
	if err != nil {
		return nil, fmt.Errorf("list lines: %w", err)
	}
	defer rows.Close()
	o.Items = []OrderItem{}
	for rows.Next() {
		var l OrderItem
		if err := rows.Scan(&l.CatalogItemID, &l.Name, &l.PriceCents, &l.Currency, &l.Qty); err != nil {
			return nil, fmt.Errorf("scan line: %w", err)
		}
		o.Items = append(o.Items, l)
	}
	return &o, rows.Err()
}

func (s *Store) getByKey(ctx context.Context, userID int64, key string) (*Order, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`SELECT id FROM orders WHERE user_id=$1 AND idempotency_key=$2`, userID, key,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("get by key: %w", err)
	}
	return s.Get(ctx, userID, id)
}

func sameItems(o *Order, in CreateInput) bool {
	if o.BranchID != in.BranchID || len(o.Items) != len(in.Items) {
		return false
	}
	byID := make(map[int64]OrderItem, len(o.Items))
	for _, l := range o.Items {
		byID[l.CatalogItemID] = l
	}
	for _, l := range in.Items {
		ol, ok := byID[l.CatalogItemID]
		if !ok || ol.Qty != l.Qty {
			return false
		}
	}
	return true
}
