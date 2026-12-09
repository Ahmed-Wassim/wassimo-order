package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/ahmed-wassim/wassimo-order/internal/order"
)

func hasPermission(r *http.Request, want string) bool {
	for _, p := range strings.Split(r.Header.Get("X-User-Permissions"), ",") {
		if strings.TrimSpace(p) == want {
			return true
		}
	}
	return false
}

func restaurantScope(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if _, err := ownerID(r); err != nil {
		respond(w, 401, map[string]string{"error": "unauthenticated"})
		return 0, false
	}
	id, err := strconv.ParseInt(r.Header.Get("X-Restaurant-Id"), 10, 64)
	if err != nil || id <= 0 {
		respond(w, 403, map[string]string{"error": "restaurant scope required"})
		return 0, false
	}
	return id, true
}

func requireRestaurantOrder(w http.ResponseWriter, r *http.Request, permission string) (int64, int64, bool) {
	if !hasPermission(r, permission) {
		respond(w, 403, map[string]string{"error": "forbidden"})
		return 0, 0, false
	}
	restaurantID, ok := restaurantScope(w, r)
	if !ok {
		return 0, 0, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		respond(w, 400, map[string]string{"error": "invalid order id"})
		return 0, 0, false
	}
	return restaurantID, id, true
}

func validStatus(raw string) bool {
	switch order.OrderStatus(raw) {
	case order.OrderPending, order.OrderPaid, order.OrderAccepted,
		order.OrderPreparing, order.OrderReady, order.OrderCancelled, order.OrderRejected:
		return true
	default:
		return false
	}
}

func (a *API) restaurantList(w http.ResponseWriter, r *http.Request) {
	if !hasPermission(r, "orders.read_all") {
		respond(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	restaurantID, ok := restaurantScope(w, r)
	if !ok {
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && !validStatus(status) {
		respond(w, 400, map[string]string{"error": "invalid status"})
		return
	}
	orders, err := a.orders.RestaurantList(r.Context(), restaurantID, status)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 200, map[string]any{"orders": orders})
}

func (a *API) restaurantGet(w http.ResponseWriter, r *http.Request) {
	restaurantID, id, ok := requireRestaurantOrder(w, r, "orders.read_all")
	if !ok {
		return
	}
	found, err := a.orders.RestaurantGet(r.Context(), restaurantID, id)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 200, map[string]any{"order": found})
}

func (a *API) acceptOrder(w http.ResponseWriter, r *http.Request) {
	a.restaurantTransition(w, r, "orders.accept", order.OrderAccepted)
}

func (a *API) rejectOrder(w http.ResponseWriter, r *http.Request) {
	a.restaurantTransition(w, r, "orders.reject", order.OrderRejected)
}

func (a *API) preparingOrder(w http.ResponseWriter, r *http.Request) {
	a.restaurantTransition(w, r, "orders.prepare", order.OrderPreparing)
}

func (a *API) readyOrder(w http.ResponseWriter, r *http.Request) {
	a.restaurantTransition(w, r, "orders.ready", order.OrderReady)
}

func (a *API) restaurantTransition(w http.ResponseWriter, r *http.Request, permission string, next order.OrderStatus) {
	restaurantID, id, ok := requireRestaurantOrder(w, r, permission)
	if !ok {
		return
	}
	moved, err := a.orders.RestaurantTransition(r.Context(), restaurantID, id, next)
	if err != nil {
		failOrder(w, err)
		return
	}
	respond(w, 200, map[string]any{"order": moved})
}
