package currency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	textcurrency "golang.org/x/text/currency"
)

const (
	SourceFrankfurter = "frankfurter"
	SourceERAPI       = "er-api"
)

type ProviderResult string

const (
	ProviderResultSuccess ProviderResult = "success"
	ProviderResultError   ProviderResult = "error"
)

type Rate struct {
	Pair      string    `json:"pair"`
	Value     string    `json:"value"`
	Source    string    `json:"source"`
	FetchedAt time.Time `json:"fetched_at"`
	AsOf      time.Time `json:"as_of"`
}

var ErrUnavailable = errors.New("exchange rate unavailable")

type Source struct {
	Name string
	URL  string
}

type Client struct {
	base    string
	quotes  map[string]bool
	sources []Source
	http    *http.Client
}

func New(base string, quotes []string, sources []Source, timeout time.Duration) *Client {
	c := &Client{
		base:    strings.ToUpper(strings.TrimSpace(base)),
		quotes:  map[string]bool{},
		sources: sources,
		http:    &http.Client{Timeout: timeout},
	}
	for _, q := range quotes {
		c.quotes[strings.ToUpper(strings.TrimSpace(q))] = true
	}
	return c
}

func KnownSource(name string) bool {
	return name == SourceFrankfurter || name == SourceERAPI
}

func MinorUnitScale(code string) (int, error) {
	unit, err := textcurrency.ParseISO(strings.ToUpper(strings.TrimSpace(code)))
	if err != nil || unit == textcurrency.XXX {
		return 0, fmt.Errorf("unsupported currency %q: %w", code, ErrUnavailable)
	}
	scale, _ := textcurrency.Standard.Rounding(unit)
	return scale, nil
}

func (c *Client) Latest(ctx context.Context, quote string) (Rate, error) {
	quote = strings.ToUpper(strings.TrimSpace(quote))
	if quote == c.base {
		return Rate{}, fmt.Errorf("the base currency needs no rate: %w", ErrUnavailable)
	}
	if !c.quotes[quote] {
		return Rate{}, fmt.Errorf("unsupported quote %q: %w", quote, ErrUnavailable)
	}
	for _, s := range c.sources {
		if r, err := c.fetchSource(ctx, s, quote); err == nil {
			return r, nil
		}
	}
	return Rate{}, ErrUnavailable
}

func (c *Client) QuoteAll(ctx context.Context) ([]Rate, []string) {
	quotes := make([]string, 0, len(c.quotes))
	for q := range c.quotes {
		quotes = append(quotes, q)
	}
	sort.Strings(quotes)

	rates := make([]Rate, len(quotes))
	broken := make([]string, 0)
	var wg sync.WaitGroup
	brokenFlags := make([]bool, len(quotes))
	for i, q := range quotes {
		wg.Add(1)
		go func(i int, q string) {
			defer wg.Done()
			for _, s := range c.sources {
				if r, err := c.fetchSource(ctx, s, q); err == nil {
					rates[i] = r
					return
				}
			}
			brokenFlags[i] = true
		}(i, q)
	}
	wg.Wait()

	good := make([]Rate, 0, len(quotes))
	for _, r := range rates {
		if r.Value != "" {
			good = append(good, r)
		}
	}
	for i, failed := range brokenFlags {
		if failed {
			broken = append(broken, quotes[i])
		}
	}
	return good, broken
}

func (c *Client) fetchSource(ctx context.Context, s Source, quote string) (Rate, error) {
	var u string
	switch s.Name {
	case SourceFrankfurter:
		u = fmt.Sprintf("%s/v2/rate/%s/%s", s.URL, c.base, quote)
	case SourceERAPI:
		u = fmt.Sprintf("%s/v6/latest/%s", s.URL, c.base)
	default:
		return Rate{}, fmt.Errorf("unknown rate source adapter %q: %w", s.Name, ErrUnavailable)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Rate{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	req.Header.Set("Accept", "application/json")

	res, err := c.http.Do(req)
	if err != nil {
		return Rate{}, fmt.Errorf("%w: rate source %s unreachable: %w", ErrUnavailable, s.Name, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Rate{}, fmt.Errorf("%w: rate source %s responded %d", ErrUnavailable, s.Name, res.StatusCode)
	}

	var payload struct {
		Date               string                 `json:"date"`
		Base               string                 `json:"base"`
		Quote              string                 `json:"quote"`
		Result             ProviderResult         `json:"result"`
		BaseCode           string                 `json:"base_code"`
		TimeLastUpdateUnix int64                  `json:"time_last_update_unix"`
		Rate               json.Number            `json:"rate"`
		Rates              map[string]json.Number `json:"rates"`
	}
	dec := json.NewDecoder(res.Body)
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return Rate{}, fmt.Errorf("%w: source %s bad body: %w", ErrUnavailable, s.Name, err)
	}

	var num json.Number
	var asOf time.Time
	switch s.Name {
	case SourceFrankfurter:
		if !strings.EqualFold(payload.Base, c.base) || !strings.EqualFold(payload.Quote, quote) {
			return Rate{}, fmt.Errorf("%w: source %s returned the wrong currency pair", ErrUnavailable, s.Name)
		}
		num = payload.Rate
		asOf, err = time.Parse("2006-01-02", payload.Date)
		if err != nil {
			return Rate{}, fmt.Errorf("%w: source %s returned an invalid date", ErrUnavailable, s.Name)
		}
	case SourceERAPI:
		if payload.Result == ProviderResultError {
			return Rate{}, fmt.Errorf("%w: source %s reported failure", ErrUnavailable, s.Name)
		}
		if payload.Result != ProviderResultSuccess || !strings.EqualFold(payload.BaseCode, c.base) || payload.TimeLastUpdateUnix <= 0 {
			return Rate{}, fmt.Errorf("%w: source %s returned invalid rate metadata", ErrUnavailable, s.Name)
		}
		n, ok := payload.Rates[quote]
		if !ok {
			num = json.Number("")
		} else {
			num = n
		}
		asOf = time.Unix(payload.TimeLastUpdateUnix, 0).UTC()
	}
	if num.String() == "" {
		return Rate{}, fmt.Errorf("%w: no rate for %q from source %s", ErrUnavailable, quote, s.Name)
	}
	rat, ok := new(big.Rat).SetString(num.String())
	if !ok || rat.Sign() <= 0 {
		return Rate{}, fmt.Errorf("%w: rate %q from %s not a positive decimal", ErrUnavailable, num.String(), s.Name)
	}
	return Rate{
		Pair:      c.base + "/" + quote,
		Value:     num.String(),
		Source:    s.Name,
		FetchedAt: time.Now().UTC(),
		AsOf:      asOf.UTC(),
	}, nil
}

func Convert(totalMinor int64, baseCode, quoteCode string, r Rate) (int64, error) {
	if totalMinor <= 0 {
		return 0, fmt.Errorf("non-positive total for conversion: %w", ErrUnavailable)
	}
	rat, ok := new(big.Rat).SetString(r.Value)
	if !ok || rat.Sign() <= 0 {
		return 0, fmt.Errorf("bad rate %q: %w", r.Value, ErrUnavailable)
	}

	baseScale, err := MinorUnitScale(baseCode)
	if err != nil {
		return 0, err
	}
	quoteScale, err := MinorUnitScale(quoteCode)
	if err != nil {
		return 0, err
	}

	exact := new(big.Rat).Mul(rat, new(big.Rat).SetInt64(totalMinor))
	shift := quoteScale - baseScale
	if shift > 0 {
		factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(shift)), nil)
		exact.Mul(exact, new(big.Rat).SetInt(factor))
	} else if shift < 0 {
		factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-shift)), nil)
		exact.Quo(exact, new(big.Rat).SetInt(factor))
	}
	minor, ok := new(big.Int).SetString(exact.FloatString(0), 10)
	if !ok || !minor.IsInt64() {
		return 0, fmt.Errorf("converted amount overflows int64: %w", ErrUnavailable)
	}
	return minor.Int64(), nil
}
