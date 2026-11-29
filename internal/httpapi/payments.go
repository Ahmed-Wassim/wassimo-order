package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/ahmed-wassim/wassimo-order/internal/app"
	"github.com/ahmed-wassim/wassimo-order/internal/order"
	"github.com/ahmed-wassim/wassimo-order/internal/payment"
)

type PaymentHandlers struct {
	client *payment.Client
	orders *app.OrderService
	flow   *app.PaymentService
}

func NewPaymentHandlers(client *payment.Client, orders *app.OrderService, flow *app.PaymentService) *PaymentHandlers {
	return &PaymentHandlers{client: client, orders: orders, flow: flow}
}

func (h *PaymentHandlers) getOrder(w http.ResponseWriter, r *http.Request, owner, orderID int64) (*order.Order, bool) {
	o, err := h.orders.Get(r.Context(), owner, orderID)
	if err != nil {
		failPayment(w, err)
		return nil, false
	}
	return o, true
}

func paymentID(w http.ResponseWriter, o *order.Order) (string, bool) {
	if o.PaymentID == nil || *o.PaymentID == "" {
		respond(w, 404, map[string]string{"error": "payment not found"})
		return "", false
	}
	return *o.PaymentID, true
}

func failPayment(w http.ResponseWriter, err error) {
	var se *payment.StatusError
	switch {
	case errors.Is(err, order.ErrNoOrder):
		respond(w, 404, map[string]string{"error": "order not found"})
	case errors.Is(err, order.ErrStoreDown), errors.Is(err, payment.ErrUnavailable):
		respond(w, 503, map[string]string{"error": "dependency unavailable"})
	case errors.Is(err, order.ErrPaymentAttemptConflict):
		respond(w, 409, map[string]string{"error": "payment attempt request conflict"})
	case errors.Is(err, order.ErrBadMove):
		respond(w, 409, map[string]string{"error": "order cannot be paid"})
	case errors.As(err, &se):
		if se.Status == 401 || se.Status == 403 {
			log.Printf("payment: upstream auth %d", se.Status)
			respond(w, 503, map[string]string{"error": "dependency unavailable"})
			return
		}
		msg := se.Code
		if msg == "" {
			msg = "payment request failed"
		}
		respond(w, se.Status, map[string]string{"error": msg})
	default:
		respond(w, 500, map[string]string{"error": "internal"})
	}
}

func payableAmountCurrency(o *order.Order) (int64, string) {
	if o.ChargeAmountMinor != nil && o.ChargeCurrency != nil && *o.ChargeCurrency != "" {
		return *o.ChargeAmountMinor, *o.ChargeCurrency
	}
	return o.Total, o.Currency
}

func (h *PaymentHandlers) Options(w http.ResponseWriter, r *http.Request) {
	if _, err := ownerID(r); err != nil {
		respond(w, 401, map[string]string{"error": "unauthenticated"})
		return
	}
	opts, err := h.client.Options(r.Context(), r.URL.Query().Get("currency"))
	if err != nil {
		failPayment(w, err)
		return
	}
	respond(w, 200, opts)
}

type payRequest struct {
	ProviderAccountID string                   `json:"provider_account_id"`
	Method            string                   `json:"method"`
	CustomerDetails   *payment.CustomerDetails `json:"customer_details"`
}

func (h *PaymentHandlers) Pay(w http.ResponseWriter, r *http.Request) {
	owner, orderID, ok := orderIDs(w, r)
	if !ok {
		return
	}

	var in payRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.ProviderAccountID == "" || in.Method == "" {
		respond(w, 400, map[string]string{"error": "provider_account_id and method required"})
		return
	}
	if in.CustomerDetails == nil || in.CustomerDetails.Name == "" || in.CustomerDetails.Email == "" {
		respond(w, 400, map[string]string{"error": "customer_details.name and customer_details.email required"})
		return
	}

	o, ok := h.getOrder(w, r, owner, orderID)
	if !ok {
		return
	}
	if o.Status != order.OrderPending {
		if o.PaymentID == nil || *o.PaymentID == "" {
			respond(w, 409, map[string]string{"error": "order cannot be paid"})
			return
		}
		pay, err := h.client.GetPayment(r.Context(), *o.PaymentID)
		if err != nil {
			failPayment(w, err)
			return
		}
		respond(w, 200, map[string]any{
			"order_id": orderID, "payment_id": *o.PaymentID,
			"redirect_url": nil, "payment_status": pay.Status,
		})
		return
	}

	amount, currency := payableAmountCurrency(o)
	if amount <= 0 {
		respond(w, 422, map[string]string{"error": "order amount must be positive"})
		return
	}
	result, err := h.flow.Pay(r.Context(), owner, orderID, payment.CreatePaymentRequest{
		AmountMinor:       amount,
		Currency:          currency,
		ProviderAccountID: in.ProviderAccountID,
		Method:            in.Method,
		CustomerDetails:   *in.CustomerDetails,
	})
	if errors.Is(err, app.ErrChargeUncertain) {
		respond(w, 502, map[string]any{"order_id": orderID, "payment_id": result.PaymentID, "error": "charge failed"})
		return
	}
	if err != nil {
		failPayment(w, err)
		return
	}
	if result.Created {
		respond(w, 201, map[string]any{
			"order_id": orderID, "payment_id": result.PaymentID,
			"redirect_url": result.RedirectURL,
		})
		return
	}
	respond(w, 200, map[string]any{
		"order_id": orderID, "payment_id": result.PaymentID,
		"redirect_url": result.RedirectURL, "payment_status": result.Status,
	})
}

func (h *PaymentHandlers) Status(w http.ResponseWriter, r *http.Request) {
	owner, orderID, ok := orderIDs(w, r)
	if !ok {
		return
	}
	o, ok := h.getOrder(w, r, owner, orderID)
	if !ok {
		return
	}
	id, ok := paymentID(w, o)
	if !ok {
		return
	}
	pay, err := h.client.GetPayment(r.Context(), id)
	if err != nil {
		failPayment(w, err)
		return
	}
	respond(w, 200, map[string]any{"order_id": orderID, "payment": pay})
}

func (h *PaymentHandlers) Resolve(w http.ResponseWriter, r *http.Request) {
	owner, orderID, ok := orderIDs(w, r)
	if !ok {
		return
	}
	o, ok := h.getOrder(w, r, owner, orderID)
	if !ok {
		return
	}
	id, ok := paymentID(w, o)
	if !ok {
		return
	}
	pay, err := h.client.Resolve(r.Context(), id)
	if err != nil {
		failPayment(w, err)
		return
	}
	respond(w, 200, map[string]any{"order_id": orderID, "payment": pay})
}

func (h *PaymentHandlers) Refund(w http.ResponseWriter, r *http.Request) {
	owner, orderID, ok := orderIDs(w, r)
	if !ok {
		return
	}
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		Reason      string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.AmountMinor <= 0 {
		respond(w, 400, map[string]string{"error": "amount_minor required"})
		return
	}
	o, ok := h.getOrder(w, r, owner, orderID)
	if !ok {
		return
	}
	id, ok := paymentID(w, o)
	if !ok {
		return
	}
	refund, err := h.client.RequestRefund(r.Context(), id, in.AmountMinor, in.Reason)
	if err != nil {
		failPayment(w, err)
		return
	}
	respond(w, 201, map[string]any{"order_id": orderID, "refund": refund})
}

func (h *PaymentHandlers) ResolveRefund(w http.ResponseWriter, r *http.Request) {
	owner, orderID, ok := orderIDs(w, r)
	if !ok {
		return
	}
	refundID := r.PathValue("rid")
	if refundID == "" {
		respond(w, 400, map[string]string{"error": "invalid refund id"})
		return
	}
	o, ok := h.getOrder(w, r, owner, orderID)
	if !ok {
		return
	}
	id, ok := paymentID(w, o)
	if !ok {
		return
	}
	refund, err := h.client.ResolveRefund(r.Context(), id, refundID)
	if err != nil {
		failPayment(w, err)
		return
	}
	respond(w, 200, map[string]any{"order_id": orderID, "refund": refund})
}
