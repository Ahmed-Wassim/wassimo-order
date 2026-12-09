package config

import (
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

type Config struct {
	Port        string `env:"PORT" envDefault:"8080"`
	DatabaseURL string `env:"DATABASE_URL,required,notEmpty"`
	RabbitURL   string `env:"RABBITMQ_URL"`

	Services ServicesConfig
	Payment  PaymentConfig
	Rates    RatesConfig
}

type ServicesConfig struct {
	CartURL    string `env:"CART_SERVICE_URL,required,notEmpty"`
	CatalogURL string `env:"CATALOG_SERVICE_URL,required,notEmpty"`
}

type PaymentConfig struct {
	URL    string `env:"PAYMENT_SERVICE_URL,required,notEmpty"`
	APIKey string `env:"PAYMENT_API_KEY,required,notEmpty"`
}

type RatesConfig struct {
	PrimaryURL       string   `env:"RATE_PRIMARY_URL" envDefault:"https://api.frankfurter.dev"`
	PrimarySource    string   `env:"RATE_SOURCE" envDefault:"frankfurter"`
	FallbackURL      string   `env:"RATE_FALLBACK_URL" envDefault:"https://open.er-api.com"`
	FallbackSource   string   `env:"RATE_FALLBACK_SOURCE" envDefault:"er-api"`
	TimeoutMS        int      `env:"RATE_TIMEOUT_MS" envDefault:"2000"`
	BaseCurrency     string   `env:"RATE_BASE" envDefault:"EGP"`
	QuoteCurrencies  []string `env:"RATE_QUOTES"`
	ChargeCurrencies []string `env:"CHARGE_CURRENCIES"`
}

func (r RatesConfig) Timeout() time.Duration {
	if r.TimeoutMS <= 0 {
		return 2 * time.Second
	}
	return time.Duration(r.TimeoutMS) * time.Millisecond
}

func Load() (Config, error) {
	if os.Getenv("ENV") != "prod" {
		_ = godotenv.Load()
	}

	cfg, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, err
	}

	cfg.Rates.BaseCurrency = strings.ToUpper(strings.TrimSpace(cfg.Rates.BaseCurrency))
	if strings.EqualFold(strings.TrimSpace(cfg.Rates.FallbackURL), "off") {
		cfg.Rates.FallbackURL = ""
	}
	if len(cfg.Rates.ChargeCurrencies) == 0 {
		cfg.Rates.ChargeCurrencies = append([]string{cfg.Rates.BaseCurrency}, cfg.Rates.QuoteCurrencies...)
	}
	return cfg, nil
}
