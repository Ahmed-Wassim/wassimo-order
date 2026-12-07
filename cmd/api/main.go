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

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer pool.Close()

	sources := []currency.Source{{Name: cfg.RateSource, URL: cfg.RateURL}}
	if cfg.FallbackURL != "" {
		sources = append(sources, currency.Source{Name: cfg.FallbackSource, URL: cfg.FallbackURL})
	}
	rates := currency.New(cfg.BaseCurrency, cfg.QuoteCurrencies, sources, cfg.RateTimeout)
	store := order.NewStore(pool)
	orders := app.NewOrderService(store, cart.New(cfg.CartURL), catalog.New(cfg.CatalogURL), rates, cfg.BaseCurrency, cfg.ChargeCurrencies)
	pay := payment.NewClient(cfg.PaymentURL, cfg.PaymentAPIKey)
	r := httpapi.New(orders, pay, app.NewPaymentService(pay, store), pool).Routes()

	appCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.RabbitURL != "" {
		go events.Run(appCtx, cfg.RabbitURL, store.ConsumePaymentEvent)
		go events.RunPublisher(appCtx, cfg.RabbitURL, pool)
	}

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: r}
	go func() {
		log.Printf("order listening on :%s (broker=%v)", cfg.Port, cfg.RabbitURL != "")
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	<-appCtx.Done()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	_ = srv.Shutdown(shutdownCtx)
}
