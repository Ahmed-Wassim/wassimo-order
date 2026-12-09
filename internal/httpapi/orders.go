package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"github.com/ahmed-wassim/wassimo-order/internal/order"
)

func failOrder(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, order.ErrEmptyCart), errors.Is(err, order.ErrPriceMoved),
		errors.Is(err, order.ErrDeadItem), errors.Is(err, order.ErrBranchChanged):
		return c.Status(422).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, order.ErrBadCurrency):
		return c.Status(422).JSON(fiber.Map{"error": "unsupported currency"})
	case errors.Is(err, order.ErrBadAddress):
		return c.Status(422).JSON(fiber.Map{"error": "invalid delivery_address"})
	case errors.Is(err, order.ErrRateUnavailable):
		return c.Status(503).JSON(fiber.Map{"error": "rate unavailable"})
	case errors.Is(err, order.ErrNoOrder):
		return c.Status(404).JSON(fiber.Map{"error": "order not found"})
	case errors.Is(err, order.ErrBadMove):
		return c.Status(422).JSON(fiber.Map{"error": "illegal transition"})
	case errors.Is(err, order.ErrKeyConflict):
		return c.Status(409).JSON(fiber.Map{"error": "idempotency conflict"})
	case errors.Is(err, order.ErrStoreDown):
		return c.Status(503).JSON(fiber.Map{"error": "dependency unavailable"})
	default:
		return c.Status(500).JSON(fiber.Map{"error": "internal"})
	}
}

func (a *API) createOrder(c fiber.Ctx) error {
	var in struct {
		Key      string                 `json:"idempotency_key"`
		Currency string                 `json:"currency"`
		Address  *order.DeliveryAddress `json:"delivery_address"`
	}
	if err := c.Bind().JSON(&in); err != nil || in.Key == "" {
		return c.Status(400).JSON(fiber.Map{"error": "idempotency_key required"})
	}
	created, err := a.orders.Create(c.Context(), userID(c), in.Key, in.Currency, in.Address)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"order": created})
}

func (a *API) getOrder(c fiber.Ctx) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	found, err := a.orders.Get(c.Context(), userID(c), id)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": found})
}

func (a *API) cancelOrder(c fiber.Ctx) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	cancelled, err := a.orders.Cancel(c.Context(), userID(c), id)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": cancelled})
}

func (a *API) rates(c fiber.Ctx) error {
	rates, broken := a.orders.Rates(c.Context())
	if len(rates) == 0 {
		return c.Status(503).JSON(fiber.Map{"error": "rate unavailable"})
	}
	payload := fiber.Map{
		"base":  a.orders.BaseCurrency(),
		"rates": rates,
	}
	if len(broken) > 0 {
		payload["broken"] = broken
	}
	return c.Status(200).JSON(payload)
}
