package main

import (
	"context"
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
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	baseScale, err := currency.MinorUnitScale(cfg.BaseCurrency)
	if err != nil {
		log.Fatalf("config: invalid base currency %q: %v", cfg.BaseCurrency, err)
	}
	if baseScale != 2 {
		log.Fatalf("config: base currency %q must use two minor-unit digits", cfg.BaseCurrency)
	}
	for _, code := range append(cfg.QuoteCurrencies, cfg.ChargeCurrencies...) {
		if _, err := currency.MinorUnitScale(code); err != nil {
			log.Fatalf("config: invalid currency %q: %v", code, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("db pool: %v", err)
	}
	defer pool.Close()

	sources := []currency.Source{
		{Name: cfg.RateSource, URL: cfg.RateURL},
	}
	if cfg.FallbackURL != "" {
		sources = append(sources, currency.Source{
			Name: cfg.FallbackSource, URL: cfg.FallbackURL,
		})
	}
	for _, s := range sources {
		if !currency.KnownSource(s.Name) {
			log.Fatalf("config: unknown rate source adapter %q", s.Name)
		}
	}
	rateClient := currency.New(cfg.BaseCurrency, cfg.QuoteCurrencies, sources, cfg.RateTimeout)

	store := order.NewStore(pool)
	orderService := app.NewOrderService(store, cart.New(cfg.CartURL), catalog.New(cfg.CatalogURL),
		rateClient, cfg.BaseCurrency, cfg.ChargeCurrencies)

	payClient := payment.NewClient(cfg.PaymentURL, cfg.PaymentAPIKey)
	paymentFlow := app.NewPaymentService(payClient, store)
	r := httpapi.New(orderService, payClient, paymentFlow, pool).Routes()

	appCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.RabbitURL != "" {
		go events.Run(appCtx, cfg.RabbitURL, store.ConsumePaymentEvent)
		go events.RunPublisher(appCtx, cfg.RabbitURL, pool)
	}

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: r}
	go func() {
		log.Printf("order listening on :%s cart=%s catalog=%s sources=%v (base=%s) broker=%v",
			cfg.Port, cfg.CartURL, cfg.CatalogURL, sources, cfg.BaseCurrency, cfg.RabbitURL != "")
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	<-appCtx.Done()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	_ = srv.Shutdown(shutdownCtx)
}
