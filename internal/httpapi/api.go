package httpapi

import (
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/logger"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ahmed-wassim/wassimo-order/internal/app"
	"github.com/ahmed-wassim/wassimo-order/internal/payment"
)

const (
	localUserID       = "user_id"
	localRestaurantID = "restaurant_id"
)

type API struct {
	orders   *app.OrderService
	payments *payment.Client
	flow     *app.PaymentService
	pool     *pgxpool.Pool
}

func New(orders *app.OrderService, payments *payment.Client, flow *app.PaymentService, pool *pgxpool.Pool) *API {
	return &API{orders: orders, payments: payments, flow: flow, pool: pool}
}

func (a *API) App() *fiber.App {
	app := fiber.New(fiber.Config{
		ReadTimeout: 5 * time.Second,
		IdleTimeout: 60 * time.Second,
	})
	app.Use(recoverer.New(), logger.New())

	app.Get("/health", func(c fiber.Ctx) error {
		return c.Status(200).JSON(fiber.Map{"status": "ok"})
	})
	app.Get("/ready", func(c fiber.Ctx) error {
		if err := a.pool.Ping(c.Context()); err != nil {
			return c.Status(503).JSON(fiber.Map{"status": "unavailable"})
		}
		return c.Status(200).JSON(fiber.Map{"status": "ok"})
	})
	app.Get("/rates", a.rates)
	app.Get("/pay-options", a.requireUser, a.paymentOptions)

	orders := app.Group("/orders", a.requireUser)
	orders.Post("", a.createOrder)
	orders.Get("/:id", a.getOrder)
	orders.Post("/:id/cancel", a.cancelOrder)
	orders.Post("/:id/pay", a.payOrder)
	orders.Get("/:id/payment", a.paymentStatus)
	orders.Post("/:id/payment/resolve", a.resolvePayment)
	orders.Post("/:id/refunds", a.refundPayment)
	orders.Post("/:id/refunds/:rid/resolve", a.resolveRefund)

	restaurant := app.Group("/restaurant/orders", a.requireUser, a.requireRestaurant)
	restaurant.Get("", requirePermission("orders.read_all"), a.restaurantList)
	restaurant.Get("/:id", requirePermission("orders.read_all"), a.restaurantGet)
	restaurant.Post("/:id/accept", requirePermission("orders.accept"), a.acceptOrder)
	restaurant.Post("/:id/reject", requirePermission("orders.reject"), a.rejectOrder)
	restaurant.Post("/:id/preparing", requirePermission("orders.prepare"), a.preparingOrder)
	restaurant.Post("/:id/ready", requirePermission("orders.ready"), a.readyOrder)

	return app
}

func (a *API) requireUser(c fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Get("X-User-Id"), 10, 64)
	if err != nil || id <= 0 {
		return c.Status(401).JSON(fiber.Map{"error": "unauthenticated"})
	}
	c.SetLocal(localUserID, id)
	return c.Next()
}

func userID(c fiber.Ctx) int64 {
	id, _ := c.Locals(localUserID).(int64)
	return id
}

func parseOrderID(c fiber.Ctx) (int64, bool) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil || id <= 0 {
		_ = c.Status(400).JSON(fiber.Map{"error": "invalid order id"})
		return 0, false
	}
	return id, true
}
