package httpapi

import (
	"errors"
	"log"

	"github.com/gofiber/fiber/v3"

	"github.com/ahmed-wassim/wassimo-order/internal/app"
	"github.com/ahmed-wassim/wassimo-order/internal/order"
	"github.com/ahmed-wassim/wassimo-order/internal/payment"
)

func (a *API) orderPaymentID(c fiber.Ctx) (int64, string, bool) {
	orderID, ok := parseOrderID(c)
	if !ok {
		return 0, "", false
	}
	o, err := a.orders.Get(c.Context(), userID(c), orderID)
	if err != nil {
		_ = failPayment(c, err)
		return 0, "", false
	}
	if o.PaymentID == nil || *o.PaymentID == "" {
		_ = c.Status(404).JSON(fiber.Map{"error": "payment not found"})
		return 0, "", false
	}
	return orderID, *o.PaymentID, true
}

func failPayment(c fiber.Ctx, err error) error {
	var se *payment.StatusError
	switch {
	case errors.Is(err, order.ErrNoOrder):
		return c.Status(404).JSON(fiber.Map{"error": "order not found"})
	case errors.Is(err, order.ErrStoreDown), errors.Is(err, payment.ErrUnavailable):
		return c.Status(503).JSON(fiber.Map{"error": "dependency unavailable"})
	case errors.Is(err, order.ErrPaymentAttemptConflict):
		return c.Status(409).JSON(fiber.Map{"error": "payment attempt request conflict"})
	case errors.Is(err, order.ErrBadMove):
		return c.Status(409).JSON(fiber.Map{"error": "order cannot be paid"})
	case errors.As(err, &se):
		if se.Status == 401 || se.Status == 403 {
			log.Printf("payment: upstream auth %d", se.Status)
			return c.Status(503).JSON(fiber.Map{"error": "dependency unavailable"})
		}
		msg := se.Code
		if msg == "" {
			msg = "payment request failed"
		}
		return c.Status(se.Status).JSON(fiber.Map{"error": msg})
	default:
		return c.Status(500).JSON(fiber.Map{"error": "internal"})
	}
}

func payableAmountCurrency(o *order.Order) (int64, string) {
	if o.ChargeAmountMinor != nil && o.ChargeCurrency != nil && *o.ChargeCurrency != "" {
		return *o.ChargeAmountMinor, *o.ChargeCurrency
	}
	return o.Total, o.Currency
}

func (a *API) paymentOptions(c fiber.Ctx) error {
	opts, err := a.payments.Options(c.Context(), c.Query("currency"))
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(200).JSON(opts)
}

type payRequest struct {
	ProviderAccountID string                   `json:"provider_account_id"`
	Method            string                   `json:"method"`
	CustomerDetails   *payment.CustomerDetails `json:"customer_details"`
}

func (a *API) payOrder(c fiber.Ctx) error {
	orderID, ok := parseOrderID(c)
	if !ok {
		return nil
	}

	var in payRequest
	if err := c.Bind().JSON(&in); err != nil || in.ProviderAccountID == "" || in.Method == "" {
		return c.Status(400).JSON(fiber.Map{"error": "provider_account_id and method required"})
	}
	if in.CustomerDetails == nil || in.CustomerDetails.Name == "" || in.CustomerDetails.Email == "" {
		return c.Status(400).JSON(fiber.Map{"error": "customer_details.name and customer_details.email required"})
	}

	owner := userID(c)
	o, err := a.orders.Get(c.Context(), owner, orderID)
	if err != nil {
		return failPayment(c, err)
	}
	if o.Status != order.OrderPending {
		if o.PaymentID == nil || *o.PaymentID == "" {
			return c.Status(409).JSON(fiber.Map{"error": "order cannot be paid"})
		}
		pay, err := a.payments.GetPayment(c.Context(), *o.PaymentID)
		if err != nil {
			return failPayment(c, err)
		}
		return c.Status(200).JSON(fiber.Map{
			"order_id": orderID, "payment_id": *o.PaymentID,
			"redirect_url": nil, "payment_status": pay.Status,
		})
	}

	amount, currency := payableAmountCurrency(o)
	if amount <= 0 {
		return c.Status(422).JSON(fiber.Map{"error": "order amount must be positive"})
	}
	result, err := a.flow.Pay(c.Context(), owner, orderID, payment.CreatePaymentRequest{
		AmountMinor:       amount,
		Currency:          currency,
		ProviderAccountID: in.ProviderAccountID,
		Method:            in.Method,
		CustomerDetails:   *in.CustomerDetails,
	})
	if errors.Is(err, app.ErrChargeUncertain) {
		return c.Status(502).JSON(fiber.Map{"order_id": orderID, "payment_id": result.PaymentID, "error": "charge failed"})
	}
	if err != nil {
		return failPayment(c, err)
	}
	if result.Created {
		return c.Status(201).JSON(fiber.Map{
			"order_id": orderID, "payment_id": result.PaymentID,
			"redirect_url": result.RedirectURL,
		})
	}
	return c.Status(200).JSON(fiber.Map{
		"order_id": orderID, "payment_id": result.PaymentID,
		"redirect_url": result.RedirectURL, "payment_status": result.Status,
	})
}

func (a *API) paymentStatus(c fiber.Ctx) error {
	orderID, id, ok := a.orderPaymentID(c)
	if !ok {
		return nil
	}
	pay, err := a.payments.GetPayment(c.Context(), id)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order_id": orderID, "payment": pay})
}

func (a *API) resolvePayment(c fiber.Ctx) error {
	orderID, id, ok := a.orderPaymentID(c)
	if !ok {
		return nil
	}
	pay, err := a.payments.Resolve(c.Context(), id)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order_id": orderID, "payment": pay})
}

func (a *API) refundPayment(c fiber.Ctx) error {
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		Reason      string `json:"reason"`
	}
	if err := c.Bind().JSON(&in); err != nil || in.AmountMinor <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "amount_minor required"})
	}
	orderID, id, ok := a.orderPaymentID(c)
	if !ok {
		return nil
	}
	refund, err := a.payments.RequestRefund(c.Context(), id, in.AmountMinor, in.Reason)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"order_id": orderID, "refund": refund})
}

func (a *API) resolveRefund(c fiber.Ctx) error {
	refundID := c.Params("rid")
	if refundID == "" {
		return c.Status(400).JSON(fiber.Map{"error": "invalid refund id"})
	}
	orderID, id, ok := a.orderPaymentID(c)
	if !ok {
		return nil
	}
	refund, err := a.payments.ResolveRefund(c.Context(), id, refundID)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order_id": orderID, "refund": refund})
}
