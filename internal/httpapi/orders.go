package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ahmed-wassim/wassimo-order/internal/order"
)

func failOrder(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, order.ErrEmptyCart), errors.Is(err, order.ErrPriceMoved),
		errors.Is(err, order.ErrDeadItem), errors.Is(err, order.ErrBranchChanged):
		respond(w, 422, map[string]string{"error": err.Error()})
	case errors.Is(err, order.ErrBadCurrency):
		respond(w, 422, map[string]string{"error": "unsupported currency"})
	case errors.Is(err, order.ErrBadAddress):
		respond(w, 422, map[string]string{"error": "invalid delivery_address"})
	case errors.Is(err, order.ErrRateUnavailable):
		respond(w, 503, map[string]string{"error": "rate unavailable"})
	case errors.Is(err, order.ErrNoOrder):
		respond(w, 404, map[string]string{"error": "order not found"})
	case errors.Is(err, order.ErrBadMove):
		respond(w, 422, map[string]string{"error": "illegal transition"})
	case errors.Is(err, order.ErrKeyConflict):
		respond(w, 409, map[string]string{"error": "idempotency conflict"})
	case errors.Is(err, order.ErrStoreDown):
		respond(w, 503, map[string]string{"error": "dependency unavailable"})
	default:
		respond(w, 500, map[string]string{"error": "internal"})
	}
}

func (a *API) createOrder(w http.ResponseWriter, r *http.Request) {
	owner, err := ownerID(r)
	if err != nil {
		respond(w, 401, map[string]string{"error": "unauthenticated"})
		return
	}
	var in struct {
		Key      string                 `json:"idempotency_key"`
		Currency string                 `json:"currency"`
		Address  *order.DeliveryAddress `json:"delivery_address"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Key == "" {
		respond(w, 400, map[string]string{"error": "idempotency_key required"})
		return
	}
	created, err := a.orders.Create(r.Context(), owner, in.Key, in.Currency, in.Address)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 201, map[string]any{"order": created})
}

func (a *API) getOrder(w http.ResponseWriter, r *http.Request) {
	owner, id, ok := orderIDs(w, r)
	if !ok {
		return
	}
	found, err := a.orders.Get(r.Context(), owner, id)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 200, map[string]any{"order": found})
}

func (a *API) cancelOrder(w http.ResponseWriter, r *http.Request) {
	owner, id, ok := orderIDs(w, r)
	if !ok {
		return
	}
	cancelled, err := a.orders.Cancel(r.Context(), owner, id)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 200, map[string]any{"order": cancelled})
}

func (a *API) rates(w http.ResponseWriter, r *http.Request) {
	rates, broken := a.orders.Rates(r.Context())
	if len(rates) == 0 {
		respond(w, 503, map[string]any{"error": "rate unavailable"})
		return
	}
	payload := map[string]any{
		"base":  a.orders.BaseCurrency(),
		"rates": rates,
	}
	if len(broken) > 0 {
		payload["broken"] = broken
	}
	respond(w, 200, payload)
}
