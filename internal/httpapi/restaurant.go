package httpapi

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/ahmed-wassim/wassimo-order/internal/order"
)

func (a *API) requireRestaurant(c fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Get("X-Restaurant-Id"), 10, 64)
	if err != nil || id <= 0 {
		return c.Status(403).JSON(fiber.Map{"error": "restaurant scope required"})
	}
	c.SetLocal(localRestaurantID, id)
	return c.Next()
}

func restaurantID(c fiber.Ctx) int64 {
	id, _ := c.Locals(localRestaurantID).(int64)
	return id
}

func requirePermission(want string) fiber.Handler {
	return func(c fiber.Ctx) error {
		for _, p := range strings.Split(c.Get("X-User-Permissions"), ",") {
			if strings.TrimSpace(p) == want {
				return c.Next()
			}
		}
		return c.Status(403).JSON(fiber.Map{"error": "forbidden"})
	}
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

func (a *API) restaurantList(c fiber.Ctx) error {
	status := strings.TrimSpace(c.Query("status"))
	if status != "" && !validStatus(status) {
		return c.Status(400).JSON(fiber.Map{"error": "invalid status"})
	}
	orders, err := a.orders.RestaurantList(c.Context(), restaurantID(c), status)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"orders": orders})
}

func (a *API) restaurantGet(c fiber.Ctx) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	found, err := a.orders.RestaurantGet(c.Context(), restaurantID(c), id)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": found})
}

func (a *API) acceptOrder(c fiber.Ctx) error {
	return a.restaurantTransition(c, order.OrderAccepted)
}

func (a *API) rejectOrder(c fiber.Ctx) error {
	return a.restaurantTransition(c, order.OrderRejected)
}

func (a *API) preparingOrder(c fiber.Ctx) error {
	return a.restaurantTransition(c, order.OrderPreparing)
}

func (a *API) readyOrder(c fiber.Ctx) error {
	return a.restaurantTransition(c, order.OrderReady)
}

func (a *API) restaurantTransition(c fiber.Ctx, next order.OrderStatus) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	moved, err := a.orders.RestaurantTransition(c.Context(), restaurantID(c), id, next)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": moved})
}
