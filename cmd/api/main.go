package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ahmed-wassim/wassimo-order/internal/app"
	"github.com/ahmed-wassim/wassimo-order/internal/cart"
	"github.com/ahmed-wassim/wassimo-order/internal/catalog"
	"github.com/ahmed-wassim/wassimo-order/internal/config"
	"github.com/ahmed-wassim/wassimo-order/internal/currency"
	"github.com/ahmed-wassim/wassimo-order/internal/events"
	"github.com/ahmed-wassim/wassimo-order/internal/httpapi"
	"github.com/ahmed-wassim/wassimo-order/internal/order"
	"github.com/ahmed-wassim/wassimo-order/internal/payment"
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

	sources := []currency.Source{{Name: cfg.Rates.PrimarySource, URL: cfg.Rates.PrimaryURL}}
	if cfg.Rates.FallbackURL != "" {
		sources = append(sources, currency.Source{Name: cfg.Rates.FallbackSource, URL: cfg.Rates.FallbackURL})
	}
	rates := currency.New(cfg.Rates.BaseCurrency, cfg.Rates.QuoteCurrencies, sources, cfg.Rates.Timeout())
	store := order.NewStore(pool)
	orders := app.NewOrderService(store, cart.New(cfg.Services.CartURL), catalog.New(cfg.Services.CatalogURL), rates, cfg.Rates.BaseCurrency, cfg.Rates.ChargeCurrencies)
	payments := payment.NewClient(cfg.Payment.URL, cfg.Payment.APIKey)

	if cfg.RabbitURL != "" {
		go events.Run(ctx, cfg.RabbitURL, store.ConsumePaymentEvent)
		go events.RunPublisher(ctx, cfg.RabbitURL, pool)
	}

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           httpapi.New(orders, payments, app.NewPaymentService(payments, store), pool).Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("order listening on :%s (broker=%v)", cfg.Port, cfg.RabbitURL != "")
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("HTTP server: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}
