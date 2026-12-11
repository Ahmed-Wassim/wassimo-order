package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"

	domorder "github.com/ahmed-wassim/wassimo-order/internal/domain/order"
)

func validStatus(raw string) bool {
	switch domorder.OrderStatus(raw) {
	case domorder.OrderPending, domorder.OrderPaid, domorder.OrderAccepted,
		domorder.OrderPreparing, domorder.OrderReady, domorder.OrderCancelled, domorder.OrderRejected:
		return true
	default:
		return false
	}
}

func (s *Server) restaurantList(c fiber.Ctx) error {
	status := strings.TrimSpace(c.Query("status"))
	if status != "" && !validStatus(status) {
		return c.Status(400).JSON(fiber.Map{"error": "invalid status"})
	}
	orders, err := s.orders.RestaurantList(c.Context(), restaurantID(c), status)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"orders": orders})
}

func (s *Server) restaurantGet(c fiber.Ctx) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	found, err := s.orders.RestaurantGet(c.Context(), restaurantID(c), id)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": found})
}

func (s *Server) acceptOrder(c fiber.Ctx) error {
	return s.restaurantTransition(c, domorder.OrderAccepted)
}

func (s *Server) rejectOrder(c fiber.Ctx) error {
	return s.restaurantTransition(c, domorder.OrderRejected)
}

func (s *Server) preparingOrder(c fiber.Ctx) error {
	return s.restaurantTransition(c, domorder.OrderPreparing)
}

func (s *Server) readyOrder(c fiber.Ctx) error {
	return s.restaurantTransition(c, domorder.OrderReady)
}

func (s *Server) restaurantTransition(c fiber.Ctx, next domorder.OrderStatus) error {
	id, ok := parseOrderID(c)
	if !ok {
		return nil
	}
	moved, err := s.orders.RestaurantTransition(c.Context(), restaurantID(c), id, next)
	if err != nil {
		return failOrder(c, err)
	}
	return c.Status(200).JSON(fiber.Map{"order": moved})
}
