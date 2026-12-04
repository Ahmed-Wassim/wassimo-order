package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ahmed-wassim/wassimo-order/internal/app"
	"github.com/ahmed-wassim/wassimo-order/internal/order"
)

type OrderHandlers struct {
	orders *app.OrderService
}

func NewOrderHandlers(orders *app.OrderService) *OrderHandlers {
	return &OrderHandlers{orders: orders}
}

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

func (h *OrderHandlers) Create(w http.ResponseWriter, r *http.Request) {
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
	created, err := h.orders.Create(r.Context(), owner, in.Key, in.Currency, in.Address)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 201, map[string]any{"order": created})
}

func (h *OrderHandlers) Get(w http.ResponseWriter, r *http.Request) {
	owner, id, ok := orderIDs(w, r)
	if !ok {
		return
	}
	created, err := h.orders.Get(r.Context(), owner, id)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 200, map[string]any{"order": created})
}

func (h *OrderHandlers) Cancel(w http.ResponseWriter, r *http.Request) {
	owner, id, ok := orderIDs(w, r)
	if !ok {
		return
	}
	created, err := h.orders.Cancel(r.Context(), owner, id)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 200, map[string]any{"order": created})
}

func (h *OrderHandlers) Rates(w http.ResponseWriter, r *http.Request) {
	rates, broken := h.orders.Rates(r.Context())
	if len(rates) == 0 {
		respond(w, 503, map[string]any{"error": "rate unavailable"})
		return
	}

	type pair struct {
		Quote     string `json:"quote"`
		Pair      string `json:"pair"`
		Value     string `json:"value"`
		Source    string `json:"source"`
		FetchedAt string `json:"fetched_at"`
		AsOf      string `json:"as_of"`
	}
	out := make([]pair, 0, len(rates))
	for _, rt := range rates {
		out = append(out, pair{
			Quote:     strings.TrimPrefix(rt.Pair, h.orders.BaseCurrency()+"/"),
			Pair:      rt.Pair,
			Value:     rt.Value,
			Source:    rt.Source,
			FetchedAt: rt.FetchedAt.UTC().Format(time.RFC3339),
			AsOf:      rt.AsOf.UTC().Format(time.RFC3339),
		})
	}

	payload := map[string]any{
		"base":  h.orders.BaseCurrency(),
		"rates": out,
	}
	if len(broken) > 0 {
		payload["broken"] = broken
	}
	respond(w, 200, payload)
}
