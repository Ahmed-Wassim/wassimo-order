package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ahmed-wassim/wassimo-order/internal/app"
	"github.com/ahmed-wassim/wassimo-order/internal/payment"
)

type API struct {
	orders   *OrderHandlers
	payments *PaymentHandlers
	pool     *pgxpool.Pool
}

func New(orders *app.OrderService, client *payment.Client, flow *app.PaymentService, pool *pgxpool.Pool) *API {
	return &API{
		orders:   NewOrderHandlers(orders),
		payments: NewPaymentHandlers(client, orders, flow),
		pool:     pool,
	}
}

func (a *API) Routes() *http.ServeMux {
	r := http.NewServeMux()
	r.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, 200, map[string]string{"status": "ok"})
	})
	r.HandleFunc("/ready", func(w http.ResponseWriter, req *http.Request) {
		if err := a.pool.Ping(req.Context()); err != nil {
			respond(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		respond(w, 200, map[string]string{"status": "ok"})
	})
	r.HandleFunc("/rates", a.orders.Rates)
	r.HandleFunc("POST /orders", a.orders.Create)
	r.HandleFunc("GET /orders/{id}", a.orders.Get)
	r.HandleFunc("POST /orders/{id}/cancel", a.orders.Cancel)
	r.HandleFunc("GET /pay-options", a.payments.Options)
	r.HandleFunc("POST /orders/{id}/pay", a.payments.Pay)
	r.HandleFunc("GET /orders/{id}/payment", a.payments.Status)
	r.HandleFunc("POST /orders/{id}/payment/resolve", a.payments.Resolve)
	r.HandleFunc("POST /orders/{id}/refunds", a.payments.Refund)
	r.HandleFunc("POST /orders/{id}/refunds/{rid}/resolve", a.payments.ResolveRefund)

	// Restaurant workflow (Slice 5). Scoped by X-Restaurant-Id from the JWT;
	// permission names come from the same verified token.
	r.HandleFunc("GET /restaurant/orders", a.orders.RestaurantList)
	r.HandleFunc("GET /restaurant/orders/{id}", a.orders.RestaurantGet)
	r.HandleFunc("POST /restaurant/orders/{id}/accept", a.orders.Accept)
	r.HandleFunc("POST /restaurant/orders/{id}/reject", a.orders.Reject)
	r.HandleFunc("POST /restaurant/orders/{id}/preparing", a.orders.Preparing)
	r.HandleFunc("POST /restaurant/orders/{id}/ready", a.orders.Ready)
	return r
}

func ownerID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.Header.Get("X-User-Id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("missing owner")
	}
	return id, nil
}

func orderIDs(w http.ResponseWriter, r *http.Request) (int64, int64, bool) {
	owner, err := ownerID(r)
	if err != nil {
		respond(w, 401, map[string]string{"error": "unauthenticated"})
		return 0, 0, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		respond(w, 400, map[string]string{"error": "invalid order id"})
		return 0, 0, false
	}
	return owner, id, true
}

func respond(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
