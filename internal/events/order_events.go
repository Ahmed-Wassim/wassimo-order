package events

import "encoding/json"

// Order workflow events (Slice 5). Names follow the payment precedent:
// <aggregate>.<past-tense fact>, lowercase, dots as topic segments.
const (
	EventOrderAccepted  = "order.accepted"
	EventOrderRejected  = "order.rejected"
	EventOrderPreparing = "order.preparing"
	EventOrderReady     = "order.ready"
)

// OrderStatusPayload is the fact a consumer needs to act without calling
// order back. Money stays integer minor units, like every other event.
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

// OrderEventType maps an order status to the event that announces it. Only
// statuses the restaurant drives have events in this slice.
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
