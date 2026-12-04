package order

import "time"

type OrderStatus string

const (
	OrderPending   OrderStatus = "pending"
	OrderAccepted  OrderStatus = "accepted"
	OrderPreparing OrderStatus = "preparing"
	OrderReady     OrderStatus = "ready"
	OrderCancelled OrderStatus = "cancelled"
	OrderRejected  OrderStatus = "rejected"
	OrderPaid      OrderStatus = "paid"
)

type PaymentStatus string

const (
	PaymentCreating   PaymentStatus = "creating"
	PaymentCreated    PaymentStatus = "created"
	PaymentProcessing PaymentStatus = "processing"
	PaymentSucceeded  PaymentStatus = "succeeded"
	PaymentFailed     PaymentStatus = "failed"
	PaymentExpired    PaymentStatus = "expired"
	PaymentUnknown    PaymentStatus = "unknown"
)

type OrderItem struct {
	CatalogItemID int64  `json:"catalog_item_id"`
	Name          string `json:"name"`
	PriceCents    int64  `json:"price_cents"`
	Currency      string `json:"currency"`
	Qty           int    `json:"qty"`
}

type Order struct {
	ID                    int64            `json:"id"`
	UserID                int64            `json:"user_id"`
	BranchID              int64            `json:"branch_id"`
	RestaurantID          int64            `json:"restaurant_id"`
	Status                OrderStatus      `json:"status"`
	Items                 []OrderItem      `json:"items"`
	Total                 int64            `json:"total_cents"`
	Currency              string           `json:"currency"`
	DeliveryAddress       *DeliveryAddress `json:"delivery_address,omitempty"`
	ChargeCurrency        *string          `json:"charge_currency,omitempty"`
	ChargeAmountMinor     *int64           `json:"charge_amount_minor,omitempty"`
	ExchangeRateUsed      *string          `json:"exchange_rate_used,omitempty"`
	ExchangeRateSource    *string          `json:"exchange_rate_source,omitempty"`
	ExchangeRateFetchedAt *time.Time       `json:"exchange_rate_fetched_at,omitempty"`
	ExchangeRateAsOf      *time.Time       `json:"exchange_rate_as_of,omitempty"`

	PaidAt    *time.Time `json:"paid_at,omitempty"`
	PaymentID *string    `json:"payment_id,omitempty"`
}

type PaymentAttempt struct {
	ID             int64
	OrderID        int64
	AttemptNo      int
	PaymentID      *string
	IdempotencyKey string
	Reference      string
	RequestHash    string
	AmountMinor    int64
	Currency       string
	Status         PaymentStatus
}

type CreateInput struct {
	UserID                int64
	BranchID              int64
	RestaurantID          int64
	IdempotencyKey        string
	Items                 []OrderItem
	Total                 int64
	Currency              string
	DeliveryAddress       *DeliveryAddress
	ChargeCurrency        *string
	ChargeAmountMinor     *int64
	ExchangeRateUsed      *string
	ExchangeRateSource    *string
	ExchangeRateFetchedAt *time.Time
	ExchangeRateAsOf      *time.Time
}

func (o *Order) chargedCurrency() string {
	if o.ChargeCurrency != nil {
		return *o.ChargeCurrency
	}
	return o.Currency
}
