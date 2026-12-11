package api

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	domorder "github.com/ahmed-wassim/wassimo-order/internal/domain/order"
)

func failOrder(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, domorder.ErrEmptyCart), errors.Is(err, domorder.ErrPriceMoved),
		errors.Is(err, domorder.ErrDeadItem), errors.Is(err, domorder.ErrBranchChanged):
		return c.Status(422).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, domorder.ErrBadCurrency):
		return c.Status(422).JSON(fiber.Map{"error": "unsupported currency"})
	case errors.Is(err, domorder.ErrBadAddress):
		return c.Status(422).JSON(fiber.Map{"error": "invalid delivery_address"})
	case errors.Is(err, domorder.ErrRateUnavailable):
		return c.Status(503).JSON(fiber.Map{"error": "rate unavailable"})
	case errors.Is(err, domorder.ErrNoOrder):
		return c.Status(404).JSON(fiber.Map{"error": "order not found"})
	case errors.Is(err, domorder.ErrBadMove):
		return c.Status(422).JSON(fiber.Map{"error": "illegal transition"})
	case errors.Is(err, domorder.ErrKeyConflict):
		return c.Status(409).JSON(fiber.Map{"error": "idempotency conflict"})
	case errors.Is(err, domorder.ErrStoreDown):
		return c.Status(503).JSON(fiber.Map{"error": "dependency unavailable"})
	default:
		return c.Status(500).JSON(fiber.Map{"error": "internal"})
	}
}

func (s *Server) createOrder(c fiber.Ctx) error {
	var in struct {
		Key      string                     `json:"idempotency_key"`
		Currency string                     `json:"currency"`
		Address  *domorder.DeliveryAddress  `json:"delivery_address"`
	}
	if err := c.Bind().JSON(&in); err != nil || in.Key == "" {
		return c.Status(400).JSON(fiber.Map{"error": "idempotency_key required"})
	}
	created, err := s.orders.Create(c.Context(), userID(c), in.Key, in.Currency, in.Address)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"order": created})
}

func (s *Server) getOrder(c fiber.Ctx) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	found, err := s.orders.Get(c.Context(), userID(c), id)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": found})
}

func (s *Server) cancelOrder(c fiber.Ctx) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	cancelled, err := s.orders.Cancel(c.Context(), userID(c), id)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": cancelled})
}
