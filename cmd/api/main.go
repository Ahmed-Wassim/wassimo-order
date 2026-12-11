package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ahmed-wassim/wassimo-order/internal/api"
	"github.com/ahmed-wassim/wassimo-order/internal/clients/cart"
	"github.com/ahmed-wassim/wassimo-order/internal/clients/catalog"
	"github.com/ahmed-wassim/wassimo-order/internal/clients/currency"
	"github.com/ahmed-wassim/wassimo-order/internal/clients/payment"
	"github.com/ahmed-wassim/wassimo-order/internal/config"
	"github.com/ahmed-wassim/wassimo-order/internal/messaging"
	"github.com/ahmed-wassim/wassimo-order/internal/service"
	storeorder "github.com/ahmed-wassim/wassimo-order/internal/store/order"
)

func main() {
	if err := run(); err != nil {
		log.Printf("order service: %v", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("create database pool: %w", err)
	}
	defer pool.Close()

	store := storeorder.NewStore(pool)

	rates := currency.New(
		cfg.Rates.BaseCurrency,
		cfg.Rates.QuoteCurrencies,
		cfg.Rates.PrimaryURL, cfg.Rates.PrimarySource,
		cfg.Rates.FallbackURL, cfg.Rates.FallbackSource,
		cfg.Rates.Timeout(),
	)
	orders := service.NewOrderService(store, cart.New(cfg.Services.CartURL), catalog.New(cfg.Services.CatalogURL), rates, cfg.Rates.BaseCurrency, cfg.Rates.ChargeCurrencies)
	flow := service.NewPaymentService(payment.NewClient(cfg.Payment.URL, cfg.Payment.APIKey), store)
	consumer := service.NewEventConsumer(store)

	if cfg.RabbitURL != "" {
		go messaging.Run(ctx, cfg.RabbitURL, consumer.Consume)
		go messaging.RunPublisher(ctx, cfg.RabbitURL, pool)
	}

	log.Printf("order listening on :%s (broker=%v)", cfg.Port, cfg.RabbitURL != "")
	return api.New(orders, flow, pool).App().Listen(":"+cfg.Port, fiber.ListenConfig{
		GracefulContext:       ctx,
		ShutdownTimeout:       5 * time.Second,
		DisableStartupMessage: true,
	})
}
