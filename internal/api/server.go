package api

import (
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/logger"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ahmed-wassim/wassimo-order/internal/clients/payment"
	"github.com/ahmed-wassim/wassimo-order/internal/service"
)

type Server struct {
	orders *service.OrderService
	flow   *service.PaymentService
	pool   *pgxpool.Pool
}

func New(orders *service.OrderService, flow *service.PaymentService, pool *pgxpool.Pool) *Server {
	return &Server{orders: orders, flow: flow, pool: pool}
}

func (s *Server) App() *fiber.App {
	app := fiber.New(fiber.Config{
		ReadTimeout: 5 * time.Second,
		IdleTimeout: 60 * time.Second,
	})
	app.Use(recoverer.New(), logger.New())

	app.Get("/health", func(c fiber.Ctx) error {
		return c.Status(200).JSON(fiber.Map{"status": "ok"})
	})
	app.Get("/ready", func(c fiber.Ctx) error {
		if err := s.pool.Ping(c.Context()); err != nil {
			return c.Status(503).JSON(fiber.Map{"status": "unavailable"})
		}
		return c.Status(200).JSON(fiber.Map{"status": "ok"})
	})
	app.Get("/rates", s.rates)
	app.Get("/pay-options", s.requireUser, s.paymentOptions)

	orders := app.Group("/orders", s.requireUser)
	orders.Post("", s.createOrder)
	orders.Get("/:id", s.getOrder)
	orders.Post("/:id/cancel", s.cancelOrder)
	orders.Post("/:id/pay", s.payOrder)
	orders.Get("/:id/payment", s.paymentStatus)
	orders.Post("/:id/payment/resolve", s.resolvePayment)
	orders.Post("/:id/refunds", s.refundPayment)
	orders.Post("/:id/refunds/:rid/resolve", s.resolveRefund)

	restaurant := app.Group("/restaurant/orders", s.requireUser, s.requireRestaurant)
	restaurant.Get("", requirePermission("orders.read_all"), s.restaurantList)
	restaurant.Get("/:id", requirePermission("orders.read_all"), s.restaurantGet)
	restaurant.Post("/:id/accept", requirePermission("orders.accept"), s.acceptOrder)
	restaurant.Post("/:id/reject", requirePermission("orders.reject"), s.rejectOrder)
	restaurant.Post("/:id/preparing", requirePermission("orders.prepare"), s.preparingOrder)
	restaurant.Post("/:id/ready", requirePermission("orders.ready"), s.readyOrder)

	return app
}

func (s *Server) rates(c fiber.Ctx) error {
	rates, broken := s.orders.Rates(c.Context())
	if len(rates) == 0 {
		return c.Status(503).JSON(fiber.Map{"error": "rate unavailable"})
	}
	payload := fiber.Map{
		"base":  s.orders.BaseCurrency(),
		"rates": rates,
	}
	if len(broken) > 0 {
		payload["broken"] = broken
	}
	return c.Status(200).JSON(payload)
}

func (s *Server) paymentOptions(c fiber.Ctx) error {
	opts, err := s.flow.Options(c.Context(), c.Query("currency"))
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

func parseOrderID(c fiber.Ctx) (int64, bool) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil || id <= 0 {
		_ = c.Status(400).JSON(fiber.Map{"error": "invalid order id"})
		return 0, false
	}
	return id, true
}
