package api

import (
	"errors"
	"log"

	"github.com/gofiber/fiber/v3"

	"github.com/ahmed-wassim/wassimo-order/internal/clients/payment"
	domorder "github.com/ahmed-wassim/wassimo-order/internal/domain/order"
	"github.com/ahmed-wassim/wassimo-order/internal/service"
)

func (s *Server) orderPaymentID(c fiber.Ctx) (int64, string, bool) {
	orderID, ok := parseOrderID(c)
	if !ok {
		return 0, "", false
	}
	o, err := s.orders.Get(c.Context(), userID(c), orderID)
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
	case errors.Is(err, domorder.ErrNoOrder):
		return c.Status(404).JSON(fiber.Map{"error": "order not found"})
	case errors.Is(err, domorder.ErrStoreDown), errors.Is(err, payment.ErrUnavailable):
		return c.Status(503).JSON(fiber.Map{"error": "dependency unavailable"})
	case errors.Is(err, domorder.ErrPaymentAttemptConflict):
		return c.Status(409).JSON(fiber.Map{"error": "payment attempt request conflict"})
	case errors.Is(err, domorder.ErrBadMove):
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

func payableAmountCurrency(o *domorder.Order) (int64, string) {
	if o.ChargeAmountMinor != nil && o.ChargeCurrency != nil && *o.ChargeCurrency != "" {
		return *o.ChargeAmountMinor, *o.ChargeCurrency
	}
	return o.Total, o.Currency
}

func (s *Server) payOrder(c fiber.Ctx) error {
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
	o, err := s.orders.Get(c.Context(), owner, orderID)
	if err != nil {
		return failPayment(c, err)
	}
	if o.Status != domorder.OrderPending {
		if o.PaymentID == nil || *o.PaymentID == "" {
			return c.Status(409).JSON(fiber.Map{"error": "order cannot be paid"})
		}
		pay, err := s.flow.GetPayment(c.Context(), *o.PaymentID)
		if err != nil {
			return failPayment(c, err)
		}
		return c.Status(200).JSON(fiber.Map{
			"order_id": orderID, "payment_id": *o.PaymentID,
			"redirect_url": nil, "payment_status": pay.Status,
		})
	}

	amount, cur := payableAmountCurrency(o)
	if amount <= 0 {
		return c.Status(422).JSON(fiber.Map{"error": "order amount must be positive"})
	}
	result, err := s.flow.Pay(c.Context(), owner, orderID, payment.CreatePaymentRequest{
		AmountMinor:       amount,
		Currency:          cur,
		ProviderAccountID: in.ProviderAccountID,
		Method:            in.Method,
		CustomerDetails:   *in.CustomerDetails,
	})
	if errors.Is(err, service.ErrChargeUncertain) {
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

func (s *Server) paymentStatus(c fiber.Ctx) error {
	orderID, id, ok := s.orderPaymentID(c)
	if !ok {
		return nil
	}
	pay, err := s.flow.GetPayment(c.Context(), id)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order_id": orderID, "payment": pay})
}

func (s *Server) resolvePayment(c fiber.Ctx) error {
	orderID, id, ok := s.orderPaymentID(c)
	if !ok {
		return nil
	}
	pay, err := s.flow.Resolve(c.Context(), id)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order_id": orderID, "payment": pay})
}

func (s *Server) refundPayment(c fiber.Ctx) error {
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		Reason      string `json:"reason"`
	}
	if err := c.Bind().JSON(&in); err != nil || in.AmountMinor <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "amount_minor required"})
	}
	orderID, id, ok := s.orderPaymentID(c)
	if !ok {
		return nil
	}
	refund, err := s.flow.RequestRefund(c.Context(), id, in.AmountMinor, in.Reason)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"order_id": orderID, "refund": refund})
}

func (s *Server) resolveRefund(c fiber.Ctx) error {
	refundID := c.Params("rid")
	if refundID == "" {
		return c.Status(400).JSON(fiber.Map{"error": "invalid refund id"})
	}
	orderID, id, ok := s.orderPaymentID(c)
	if !ok {
		return nil
	}
	refund, err := s.flow.ResolveRefund(c.Context(), id, refundID)
	if err != nil {
		return failPayment(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order_id": orderID, "refund": refund})
}
