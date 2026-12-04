package order

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ahmed-wassim/wassimo-order/internal/events"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// allowed is the whole order state machine. Slice 3 shipped the cancel row;
// Slice 4 added pending→paid on payment; Slice 5 adds the restaurant rows.
// Any pair not listed is rejected with 422, never silently applied.
func allowed(from, next OrderStatus) bool {
	switch {
	case from == OrderPending && next == OrderCancelled:
		return true
	case from == OrderPaid && (next == OrderAccepted || next == OrderRejected):
		return true
	case from == OrderAccepted && next == OrderPreparing:
		return true
	case from == OrderPreparing && next == OrderReady:
		return true
	default:
		return false
	}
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
		                     exchange_rate_as_of, delivery_address)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
		in.UserID, in.BranchID, in.RestaurantID, OrderPending, in.Total, in.Currency, in.IdempotencyKey,
		in.ChargeCurrency, in.ChargeAmountMinor, in.ExchangeRateUsed, in.ExchangeRateSource,
		in.ExchangeRateFetchedAt, in.ExchangeRateAsOf, in.DeliveryAddress,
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
	if sameRequest(original, in) && original.chargedCurrency() == charge {
		return original, nil
	}
	return nil, ErrKeyConflict
}

// Transition is the customer-owned move (cancel). Restaurant moves go through
// RestaurantTransition, which scopes by restaurant and writes the outbox row.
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

// RestaurantTransition changes a status and writes the matching order.* event
// in the same transaction. Either both land or neither does; the publisher is
// a separate, retrying reader of order_outbox.
func (s *Store) RestaurantTransition(ctx context.Context, restaurantID, orderID int64, next OrderStatus) (*Order, error) {
	eventType, ok := events.OrderEventType(string(next))
	if !ok {
		return nil, ErrBadMove
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, ErrStoreDown
	}
	defer tx.Rollback(ctx)

	var current OrderStatus
	var userID, branchID, total int64
	var currency string
	var addressJSON []byte
	err = tx.QueryRow(ctx,
		`SELECT status, user_id, branch_id, total_cents, currency, delivery_address
		 FROM orders WHERE id=$1 AND COALESCE(restaurant_id,0)=$2 FOR UPDATE`,
		orderID, restaurantID,
	).Scan(&current, &userID, &branchID, &total, &currency, &addressJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoOrder
	}
	if err != nil {
		return nil, ErrStoreDown
	}
	if !allowed(current, next) {
		return nil, ErrBadMove
	}

	if _, err := tx.Exec(ctx,
		`UPDATE orders SET status=$1, updated_at=NOW()
		 WHERE id=$2 AND COALESCE(restaurant_id,0)=$3`, next, orderID, restaurantID,
	); err != nil {
		return nil, fmt.Errorf("move order: %w", err)
	}

	var eventAddress json.RawMessage
	if next == OrderReady {
		eventAddress = json.RawMessage(addressJSON)
	}
	payload, err := json.Marshal(events.OrderStatusPayload{
		OrderID:         orderID,
		UserID:          userID,
		RestaurantID:    restaurantID,
		BranchID:        branchID,
		Status:          string(next),
		TotalCents:      total,
		Currency:        currency,
		DeliveryAddress: eventAddress,
	})
	if err != nil {
		return nil, fmt.Errorf("encode order event: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO order_outbox (event_type, payload, correlation_id)
		 VALUES ($1, $2, $3)`,
		eventType, payload, fmt.Sprintf("order:%d", orderID),
	); err != nil {
		return nil, fmt.Errorf("write order outbox: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, ErrStoreDown
	}
	return s.GetForRestaurant(ctx, restaurantID, orderID)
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

const orderColumns = `id, user_id, branch_id, COALESCE(restaurant_id,0), status, total_cents, currency,
	charge_currency, charge_amount_minor, exchange_rate_used, exchange_rate_source,
	exchange_rate_fetched_at, exchange_rate_as_of,
	paid_at, payment_id, delivery_address`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanOrderRow(row rowScanner) (*Order, error) {
	var o Order
	var chargeCurrency sql.NullString
	var amountMinor sql.NullInt64
	var rate, source sql.NullString
	var fetched, asOf, paidAt sql.NullTime
	var paymentID sql.NullString
	var address *DeliveryAddress
	err := row.Scan(
		&o.ID, &o.UserID, &o.BranchID, &o.RestaurantID, &o.Status, &o.Total, &o.Currency,
		&chargeCurrency, &amountMinor, &rate, &source, &fetched, &asOf, &paidAt, &paymentID,
		&address)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoOrder
		}
		return nil, fmt.Errorf("scan order: %w", err)
	}
	scanSnapshot(&o, chargeCurrency, amountMinor, rate, source, fetched, asOf)
	if paidAt.Valid {
		o.PaidAt = &paidAt.Time
	}
	if paymentID.Valid {
		o.PaymentID = &paymentID.String
	}
	o.DeliveryAddress = address
	return &o, nil
}

func (s *Store) Get(ctx context.Context, userID, orderID int64) (*Order, error) {
	return s.getByID(ctx, orderID, &userID, nil)
}

func (s *Store) GetForRestaurant(ctx context.Context, restaurantID, orderID int64) (*Order, error) {
	return s.getByID(ctx, orderID, nil, &restaurantID)
}

// getByID is the one read path for an order. Exactly one scope is supplied:
// a customer owner (userID) or a restaurant scope (restaurantID). Keeping the
// scope in the WHERE clause makes foreign ids unenumerable, like cart lines.
func (s *Store) getByID(ctx context.Context, orderID int64, userID, restaurantID *int64) (*Order, error) {
	query := `SELECT ` + orderColumns + ` FROM orders WHERE id=$1`
	args := []any{orderID}
	if userID != nil {
		query += ` AND user_id=$2`
		args = append(args, *userID)
	}
	if restaurantID != nil {
		query += ` AND COALESCE(restaurant_id,0)=$2`
		args = append(args, *restaurantID)
	}

	o, err := scanOrderRow(s.pool.QueryRow(ctx, query, args...))
	if err != nil {
		return nil, err
	}
	items, err := s.itemsByOrders(ctx, []int64{orderID})
	if err != nil {
		return nil, err
	}
	o.Items = items[orderID]
	if o.Items == nil {
		o.Items = []OrderItem{}
	}
	return o, nil
}

// ListRestaurant returns the restaurant's orders, newest first. status may be
// empty (all) or one of the known order statuses.
func (s *Store) ListRestaurant(ctx context.Context, restaurantID int64, status string) ([]Order, error) {
	query := `SELECT ` + orderColumns + ` FROM orders WHERE COALESCE(restaurant_id,0)=$1`
	args := []any{restaurantID}
	if status != "" {
		query += ` AND status=$2`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT 100`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list restaurant orders: %w", err)
	}
	defer rows.Close()

	out := []Order{}
	ids := []int64{}
	for rows.Next() {
		o, err := scanOrderRow(rows)
		if err != nil {
			return nil, err
		}
		o.Items = []OrderItem{}
		out = append(out, *o)
		ids = append(ids, o.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list restaurant orders: %w", err)
	}
	if len(ids) == 0 {
		return out, nil
	}

	items, err := s.itemsByOrders(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if lines := items[out[i].ID]; lines != nil {
			out[i].Items = lines
		}
	}
	return out, nil
}

func (s *Store) itemsByOrders(ctx context.Context, orderIDs []int64) (map[int64][]OrderItem, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT order_id, catalog_item_id, name, price_cents, currency, qty
		 FROM order_items WHERE order_id = ANY($1) ORDER BY order_id, id`, orderIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list lines: %w", err)
	}
	defer rows.Close()

	out := map[int64][]OrderItem{}
	for rows.Next() {
		var orderID int64
		var l OrderItem
		if err := rows.Scan(&orderID, &l.CatalogItemID, &l.Name, &l.PriceCents, &l.Currency, &l.Qty); err != nil {
			return nil, fmt.Errorf("scan line: %w", err)
		}
		out[orderID] = append(out[orderID], l)
	}
	return out, rows.Err()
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

func sameRequest(o *Order, in CreateInput) bool {
	if o.BranchID != in.BranchID || !reflect.DeepEqual(o.DeliveryAddress, in.DeliveryAddress) ||
		len(o.Items) != len(in.Items) {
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
