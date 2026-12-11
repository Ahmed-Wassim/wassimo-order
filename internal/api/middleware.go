package api

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
)

const (
	localUserID       = "user_id"
	localRestaurantID = "restaurant_id"
)

func (s *Server) requireUser(c fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Get("X-User-Id"), 10, 64)
	if err != nil || id <= 0 {
		return c.Status(401).JSON(fiber.Map{"error": "unauthenticated"})
	}
	c.SetLocal(localUserID, id)
	return c.Next()
}

func (s *Server) requireRestaurant(c fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Get("X-Restaurant-Id"), 10, 64)
	if err != nil || id <= 0 {
		return c.Status(403).JSON(fiber.Map{"error": "restaurant scope required"})
	}
	c.SetLocal(localRestaurantID, id)
	return c.Next()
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

func userID(c fiber.Ctx) int64 {
	id, _ := c.Locals(localUserID).(int64)
	return id
}

func restaurantID(c fiber.Ctx) int64 {
	id, _ := c.Locals(localRestaurantID).(int64)
	return id
}
