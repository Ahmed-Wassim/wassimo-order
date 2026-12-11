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
	"time"

	textcurrency "golang.org/x/text/currency"
)

const (
	SourceFrankfurter = "frankfurter"
	SourceERAPI       = "er-api"
)

type Rate struct {
	Quote     string    `json:"quote"`
	Pair      string    `json:"pair"`
	Value     string    `json:"value"`
	Source    string    `json:"source"`
	FetchedAt time.Time `json:"fetched_at"`
	AsOf      time.Time `json:"as_of"`
}

var ErrUnavailable = errors.New("exchange rate unavailable")

type source struct {
	name string
	url  string
}

type Client struct {
	base    string
	quotes  map[string]bool
	sources []source
	http    *http.Client
}

func New(base string, quotes []string, primaryURL, primarySource, fallbackURL, fallbackSource string, timeout time.Duration) *Client {
	c := &Client{
		base:   strings.ToUpper(strings.TrimSpace(base)),
		quotes: map[string]bool{},
		http:   &http.Client{Timeout: timeout},
	}
	for _, q := range quotes {
		c.quotes[strings.ToUpper(strings.TrimSpace(q))] = true
	}
	c.sources = append(c.sources, source{name: primarySource, url: primaryURL})
	if fallbackURL != "" && !strings.EqualFold(strings.TrimSpace(fallbackURL), "off") {
		c.sources = append(c.sources, source{name: fallbackSource, url: fallbackURL})
	}
	return c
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
	if quote == c.base || !c.quotes[quote] {
		return Rate{}, ErrUnavailable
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

	good := make([]Rate, 0, len(quotes))
	broken := make([]string, 0, len(quotes))
	for _, q := range quotes {
		r, err := c.Latest(ctx, q)
		if err != nil {
			broken = append(broken, q)
			continue
		}
		good = append(good, r)
	}
	return good, broken
}

func (c *Client) fetchSource(ctx context.Context, s source, quote string) (Rate, error) {
	baseURL := strings.TrimRight(s.url, "/")
	var u string
	var err error
	switch s.name {
	case SourceFrankfurter:
		u = fmt.Sprintf("%s/v2/rate/%s/%s", baseURL, c.base, quote)
	case SourceERAPI:
		u = fmt.Sprintf("%s/v6/latest/%s", baseURL, c.base)
	default:
		return Rate{}, ErrUnavailable
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Rate{}, ErrUnavailable
	}
	req.Header.Set("Accept", "application/json")

	res, err := c.http.Do(req)
	if err != nil {
		return Rate{}, ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Rate{}, ErrUnavailable
	}

	var payload struct {
		Date               string                 `json:"date"`
		Base               string                 `json:"base"`
		Quote              string                 `json:"quote"`
		Result             string                 `json:"result"`
		BaseCode           string                 `json:"base_code"`
		TimeLastUpdateUnix int64                  `json:"time_last_update_unix"`
		Rate               json.Number            `json:"rate"`
		Rates              map[string]json.Number `json:"rates"`
	}
	dec := json.NewDecoder(res.Body)
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return Rate{}, ErrUnavailable
	}

	var num json.Number
	var asOf time.Time
	switch s.name {
	case SourceFrankfurter:
		if !strings.EqualFold(payload.Base, c.base) || !strings.EqualFold(payload.Quote, quote) {
			return Rate{}, ErrUnavailable
		}
		num = payload.Rate
		asOf, err = time.Parse("2006-01-02", payload.Date)
		if err != nil {
			return Rate{}, ErrUnavailable
		}
	case SourceERAPI:
		if payload.Result != "success" ||
			!strings.EqualFold(payload.BaseCode, c.base) || payload.TimeLastUpdateUnix <= 0 {
			return Rate{}, ErrUnavailable
		}
		num = payload.Rates[quote]
		asOf = time.Unix(payload.TimeLastUpdateUnix, 0).UTC()
	}
	if num.String() == "" {
		return Rate{}, ErrUnavailable
	}
	rat, ok := new(big.Rat).SetString(num.String())
	if !ok || rat.Sign() <= 0 {
		return Rate{}, ErrUnavailable
	}
	return Rate{
		Quote:     quote,
		Pair:      c.base + "/" + quote,
		Value:     num.String(),
		Source:    s.name,
		FetchedAt: time.Now().UTC().Truncate(time.Second),
		AsOf:      asOf.UTC(),
	}, nil
}

func Convert(totalMinor int64, baseCode, quoteCode string, r Rate) (int64, error) {
	if totalMinor <= 0 {
		return 0, ErrUnavailable
	}
	rat, ok := new(big.Rat).SetString(r.Value)
	if !ok || rat.Sign() <= 0 {
		return 0, ErrUnavailable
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
		return 0, ErrUnavailable
	}
	return minor.Int64(), nil
}
