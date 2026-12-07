package events

import (
	"encoding/json"
	"time"
)

const (
	EventOrderAccepted  = "order.accepted"
	EventOrderRejected  = "order.rejected"
	EventOrderPreparing = "order.preparing"
	EventOrderReady     = "order.ready"
	EventOrderPaid      = "order.paid"
)

type OrderPaidPayload struct {
	OrderID      int64     `json:"order_id"`
	UserID       int64     `json:"user_id"`
	RestaurantID int64     `json:"restaurant_id"`
	Status       string    `json:"status"`
	TotalCents   int64     `json:"total_cents"`
	Currency     string    `json:"currency"`
	PaidAt       time.Time `json:"paid_at"`
}

type OrderStatusPayload struct {
	OrderID         int64           `json:"order_id"`
	UserID          int64           `json:"user_id"`
	RestaurantID    int64           `json:"restaurant_id"`
	BranchID        int64           `json:"branch_id"`
	Status          string          `json:"status"`
	TotalCents      int64           `json:"total_cents"`
	Currency        string          `json:"currency"`
	DeliveryAddress json.RawMessage `json:"delivery_address,omitempty"`
}

func OrderEventType(status string) (string, bool) {
	switch status {
	case "accepted":
		return EventOrderAccepted, true
	case "rejected":
		return EventOrderRejected, true
	case "preparing":
		return EventOrderPreparing, true
	case "ready":
		return EventOrderReady, true
	default:
		return "", false
	}
}
