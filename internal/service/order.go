package service

import (
	"context"
	"strings"

	"github.com/ahmed-wassim/wassimo-order/internal/clients/cart"
	"github.com/ahmed-wassim/wassimo-order/internal/clients/catalog"
	"github.com/ahmed-wassim/wassimo-order/internal/clients/currency"
	domorder "github.com/ahmed-wassim/wassimo-order/internal/domain/order"
	storeorder "github.com/ahmed-wassim/wassimo-order/internal/store/order"
)

type cartReader interface {
	GetCart(ctx context.Context, userID int64) (*cart.Cart, error)
}

type catalogLookup interface {
	Lookup(ctx context.Context, ids []int64) (map[int64]catalog.Item, error)
}

type rateProvider interface {
	Latest(ctx context.Context, quote string) (currency.Rate, error)
	QuoteAll(ctx context.Context) ([]currency.Rate, []string)
}

type OrderService struct {
	store   *storeorder.Store
	carts   cartReader
	catalog catalogLookup
	rates   rateProvider
	base    string
	allowed map[string]bool
}

func NewOrderService(
	store *storeorder.Store,
	carts *cart.Client,
	cat *catalog.Client,
	rates *currency.Client,
	base string,
	allowed []string,
) *OrderService {
	chargeCurrencies := make(map[string]bool, len(allowed))
	for _, code := range allowed {
		if c := strings.ToUpper(strings.TrimSpace(code)); c != "" {
			chargeCurrencies[c] = true
		}
	}
	return &OrderService{
		store: store, carts: carts, catalog: cat, rates: rates,
		base: base, allowed: chargeCurrencies,
	}
}

func (s *OrderService) Create(ctx context.Context, userID int64, key, chargeIn string, address *domorder.DeliveryAddress) (*domorder.Order, error) {
	if err := address.Validate(); err != nil {
		return nil, err
	}
	charge := strings.ToUpper(strings.TrimSpace(chargeIn))
	if charge == "" {
		charge = s.base
	}
	if !s.allowed[charge] {
		return nil, domorder.ErrBadCurrency
	}

	cartSnapshot, err := s.carts.GetCart(ctx, userID)
	if err != nil {
		return nil, domorder.ErrStoreDown
	}
	if cartSnapshot == nil || len(cartSnapshot.Items) == 0 {
		return nil, domorder.ErrEmptyCart
	}

	ids := make([]int64, 0, len(cartSnapshot.Items))
	for _, item := range cartSnapshot.Items {
		ids = append(ids, item.CatalogItemID)
	}
	truth, err := s.catalog.Lookup(ctx, ids)
	if err != nil {
		return nil, domorder.ErrStoreDown
	}

	items := make([]domorder.OrderItem, 0, len(cartSnapshot.Items))
	var total int64
	var restaurantID int64
	for _, cartItem := range cartSnapshot.Items {
		item, ok := truth[cartItem.CatalogItemID]
		if !ok || !item.IsAvailable {
			return nil, domorder.ErrDeadItem
		}
		if item.PriceCents != cartItem.PriceCents || item.Currency != cartItem.Currency || item.Name != cartItem.Name {
			return nil, domorder.ErrPriceMoved
		}
		if item.BranchID != cartSnapshot.BranchID || item.RestaurantID <= 0 {
			return nil, domorder.ErrBranchChanged
		}
		if restaurantID == 0 {
			restaurantID = item.RestaurantID
		} else if item.RestaurantID != restaurantID {
			return nil, domorder.ErrBranchChanged
		}
		items = append(items, domorder.OrderItem{
			CatalogItemID: cartItem.CatalogItemID,
			Name:          item.Name,
			PriceCents:    int64(item.PriceCents),
			Currency:      item.Currency,
			Qty:           cartItem.Qty,
		})
		total += int64(item.PriceCents) * int64(cartItem.Qty)
	}

	base := cartSnapshot.Items[0].Currency
	if base != s.base {
		return nil, domorder.ErrRateUnavailable
	}

	input := domorder.CreateInput{
		UserID: userID, BranchID: cartSnapshot.BranchID, RestaurantID: restaurantID,
		IdempotencyKey: key, Items: items, Total: total, Currency: base,
		DeliveryAddress: address,
	}
	if charge != base {
		rate, err := s.rates.Latest(ctx, charge)
		if err != nil {
			return nil, domorder.ErrRateUnavailable
		}
		amountMinor, err := currency.Convert(total, base, charge, rate)
		if err != nil || amountMinor <= 0 {
			return nil, domorder.ErrRateUnavailable
		}
		input.ChargeCurrency = &charge
		input.ChargeAmountMinor = &amountMinor
		input.ExchangeRateUsed = &rate.Value
		input.ExchangeRateSource = &rate.Source
		input.ExchangeRateFetchedAt = &rate.FetchedAt
		input.ExchangeRateAsOf = &rate.AsOf
	}
	return s.store.Create(ctx, input)
}

func (s *OrderService) Get(ctx context.Context, userID, orderID int64) (*domorder.Order, error) {
	return s.store.Get(ctx, userID, orderID)
}

func (s *OrderService) Cancel(ctx context.Context, userID, orderID int64) (*domorder.Order, error) {
	return s.store.Cancel(ctx, userID, orderID)
}

func (s *OrderService) RestaurantList(ctx context.Context, restaurantID int64, status string) ([]domorder.Order, error) {
	return s.store.ListRestaurant(ctx, restaurantID, status)
}

func (s *OrderService) RestaurantGet(ctx context.Context, restaurantID, orderID int64) (*domorder.Order, error) {
	return s.store.GetForRestaurant(ctx, restaurantID, orderID)
}

func (s *OrderService) RestaurantTransition(ctx context.Context, restaurantID, orderID int64, next domorder.OrderStatus) (*domorder.Order, error) {
	return s.store.RestaurantTransition(ctx, restaurantID, orderID, next)
}

func (s *OrderService) Rates(ctx context.Context) ([]currency.Rate, []string) {
	return s.rates.QuoteAll(ctx)
}

func (s *OrderService) BaseCurrency() string {
	return s.base
}
