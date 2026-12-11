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

	"github.com/ahmed-wassim/wassimo-order/internal/domain/order"
	"github.com/ahmed-wassim/wassimo-order/internal/events"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func allowed(from, next order.OrderStatus) bool {
	switch {
	case from == order.OrderPaid && (next == order.OrderAccepted || next == order.OrderRejected):
		return true
	case from == order.OrderAccepted && next == order.OrderPreparing:
		return true
	case from == order.OrderPreparing && next == order.OrderReady:
		return true
	default:
		return false
	}
}

func (s *Store) Create(ctx context.Context, in order.CreateInput) (*order.Order, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, order.ErrStoreDown
	}
	defer tx.Rollback(ctx)
	var orderID int64
	err = tx.QueryRow(ctx,
		`INSERT INTO orders (user_id, branch_id, restaurant_id, status, total_cents, currency,
		                     idempotency_key, charge_currency, charge_amount_minor,
		                     exchange_rate_used, exchange_rate_source, exchange_rate_fetched_at,
		                     exchange_rate_as_of, delivery_address)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
		in.UserID, in.BranchID, in.RestaurantID, order.OrderPending, in.Total, in.Currency, in.IdempotencyKey,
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
		return nil, order.ErrStoreDown
	}
	return s.Get(ctx, in.UserID, orderID)
}

func isDuplicateKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *Store) replayOrConflict(ctx context.Context, in order.CreateInput) (*order.Order, error) {
	original, err := s.read(ctx,
		`SELECT `+orderColumns+` FROM orders WHERE user_id=$1 AND idempotency_key=$2`,
		in.UserID, in.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	charge := in.Currency
	if in.ChargeCurrency != nil {
		charge = *in.ChargeCurrency
	}
	if sameRequest(original, in) && original.ChargedCurrency() == charge {
		return original, nil
	}
	return nil, order.ErrKeyConflict
}

func (s *Store) Cancel(ctx context.Context, userID, orderID int64) (*order.Order, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE orders SET status=$1, updated_at=NOW()
		 WHERE id=$2 AND user_id=$3 AND status=$4`,
		order.OrderCancelled, orderID, userID, order.OrderPending,
	)
	if err != nil {
		return nil, order.ErrStoreDown
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := s.pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM orders WHERE id=$1 AND user_id=$2)`,
			orderID, userID,
		).Scan(&exists); err != nil {
			return nil, order.ErrStoreDown
		}
		if !exists {
			return nil, order.ErrNoOrder
		}
		return nil, order.ErrBadMove
	}
	return s.Get(ctx, userID, orderID)
}

func (s *Store) RestaurantTransition(ctx context.Context, restaurantID, orderID int64, next order.OrderStatus) (*order.Order, error) {
	eventType, ok := events.OrderEventType(string(next))
	if !ok {
		return nil, order.ErrBadMove
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, order.ErrStoreDown
	}
	defer tx.Rollback(ctx)

	var current order.OrderStatus
	var userID, branchID, total int64
	var currency string
	var addressJSON []byte
	err = tx.QueryRow(ctx,
		`SELECT status, user_id, branch_id, total_cents, currency, delivery_address
		 FROM orders WHERE id=$1 AND COALESCE(restaurant_id,0)=$2 FOR UPDATE`,
		orderID, restaurantID,
	).Scan(&current, &userID, &branchID, &total, &currency, &addressJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, order.ErrNoOrder
	}
	if err != nil {
		return nil, order.ErrStoreDown
	}
	if !allowed(current, next) {
		return nil, order.ErrBadMove
	}

	if _, err := tx.Exec(ctx,
		`UPDATE orders SET status=$1, updated_at=NOW()
		 WHERE id=$2 AND COALESCE(restaurant_id,0)=$3`, next, orderID, restaurantID,
	); err != nil {
		return nil, fmt.Errorf("move order: %w", err)
	}

	var eventAddress json.RawMessage
	if next == order.OrderReady {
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
		return nil, order.ErrStoreDown
	}
	return s.GetForRestaurant(ctx, restaurantID, orderID)
}

const orderColumns = `id, user_id, branch_id, COALESCE(restaurant_id,0), status, total_cents, currency,
	charge_currency, charge_amount_minor, exchange_rate_used, exchange_rate_source,
	exchange_rate_fetched_at, exchange_rate_as_of,
	paid_at, payment_id, delivery_address`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanOrderRow(row rowScanner) (*order.Order, error) {
	var o order.Order
	var chargeCurrency sql.NullString
	var amountMinor sql.NullInt64
	var rate, source sql.NullString
	var fetched, asOf, paidAt sql.NullTime
	var paymentID sql.NullString
	var address *order.DeliveryAddress
	err := row.Scan(
		&o.ID, &o.UserID, &o.BranchID, &o.RestaurantID, &o.Status, &o.Total, &o.Currency,
		&chargeCurrency, &amountMinor, &rate, &source, &fetched, &asOf, &paidAt, &paymentID,
		&address)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, order.ErrNoOrder
		}
		return nil, fmt.Errorf("scan order: %w", err)
	}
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
	if paidAt.Valid {
		o.PaidAt = &paidAt.Time
	}
	if paymentID.Valid {
		o.PaymentID = &paymentID.String
	}
	o.DeliveryAddress = address
	return &o, nil
}

func (s *Store) Get(ctx context.Context, userID, orderID int64) (*order.Order, error) {
	return s.read(ctx,
		`SELECT `+orderColumns+` FROM orders WHERE id=$1 AND user_id=$2`,
		orderID, userID)
}

func (s *Store) GetForRestaurant(ctx context.Context, restaurantID, orderID int64) (*order.Order, error) {
	return s.read(ctx,
		`SELECT `+orderColumns+` FROM orders WHERE id=$1 AND COALESCE(restaurant_id,0)=$2`,
		orderID, restaurantID)
}

func (s *Store) read(ctx context.Context, query string, args ...any) (*order.Order, error) {
	o, err := scanOrderRow(s.pool.QueryRow(ctx, query, args...))
	if err != nil {
		return nil, err
	}
	items, err := s.itemsByOrders(ctx, []int64{o.ID})
	if err != nil {
		return nil, err
	}
	o.Items = items[o.ID]
	if o.Items == nil {
		o.Items = []order.OrderItem{}
	}
	return o, nil
}

func (s *Store) ListRestaurant(ctx context.Context, restaurantID int64, status string) ([]order.Order, error) {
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

	out := []order.Order{}
	ids := []int64{}
	for rows.Next() {
		o, err := scanOrderRow(rows)
		if err != nil {
			return nil, err
		}
		o.Items = []order.OrderItem{}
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

func (s *Store) itemsByOrders(ctx context.Context, orderIDs []int64) (map[int64][]order.OrderItem, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT order_id, catalog_item_id, name, price_cents, currency, qty
		 FROM order_items WHERE order_id = ANY($1) ORDER BY order_id, id`, orderIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list lines: %w", err)
	}
	defer rows.Close()

	out := map[int64][]order.OrderItem{}
	for rows.Next() {
		var orderID int64
		var l order.OrderItem
		if err := rows.Scan(&orderID, &l.CatalogItemID, &l.Name, &l.PriceCents, &l.Currency, &l.Qty); err != nil {
			return nil, fmt.Errorf("scan line: %w", err)
		}
		out[orderID] = append(out[orderID], l)
	}
	return out, rows.Err()
}

func sameRequest(o *order.Order, in order.CreateInput) bool {
	if o.BranchID != in.BranchID || !reflect.DeepEqual(o.DeliveryAddress, in.DeliveryAddress) ||
		len(o.Items) != len(in.Items) {
		return false
	}
	byID := make(map[int64]order.OrderItem, len(o.Items))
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

func (s *Store) BeginTx(ctx context.Context) (pgx.Tx, error) {
	return s.pool.Begin(ctx)
}
