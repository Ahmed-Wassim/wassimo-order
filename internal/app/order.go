package app

import (
	"context"
	"strings"

	"github.com/ahmed-wassim/wassimo-order/internal/cart"
	"github.com/ahmed-wassim/wassimo-order/internal/catalog"
	"github.com/ahmed-wassim/wassimo-order/internal/currency"
	"github.com/ahmed-wassim/wassimo-order/internal/order"
)

type OrderService struct {
	store   *order.Store
	carts   *cart.Client
	catalog *catalog.Client
	rates   *currency.Client
	base    string
	allowed map[string]bool
}

func NewOrderService(store *order.Store, carts *cart.Client, catalog *catalog.Client,
	rates *currency.Client, base string, allowed []string) *OrderService {
	chargeCurrencies := make(map[string]bool, len(allowed))
	for _, code := range allowed {
		if c := strings.ToUpper(strings.TrimSpace(code)); c != "" {
			chargeCurrencies[c] = true
		}
	}
	return &OrderService{
		store: store, carts: carts, catalog: catalog, rates: rates,
		base: base, allowed: chargeCurrencies,
	}
}

func (s *OrderService) Create(ctx context.Context, userID int64, key, chargeIn string, address *order.DeliveryAddress) (*order.Order, error) {
	if err := address.Validate(); err != nil {
		return nil, err
	}
	charge := strings.ToUpper(strings.TrimSpace(chargeIn))
	if charge == "" {
		charge = s.base
	}
	if !s.allowed[charge] {
		return nil, order.ErrBadCurrency
	}

	cartSnapshot, err := s.carts.GetCart(ctx, userID)
	if err != nil {
		return nil, order.ErrStoreDown
	}
	if cartSnapshot == nil || len(cartSnapshot.Items) == 0 {
		return nil, order.ErrEmptyCart
	}

	ids := make([]int64, 0, len(cartSnapshot.Items))
	for _, item := range cartSnapshot.Items {
		ids = append(ids, item.CatalogItemID)
	}
	truth, err := s.catalog.Lookup(ctx, ids)
	if err != nil {
		return nil, order.ErrStoreDown
	}

	items := make([]order.OrderItem, 0, len(cartSnapshot.Items))
	var total int64
	var restaurantID int64
	for _, cartItem := range cartSnapshot.Items {
		item, ok := truth[cartItem.CatalogItemID]
		if !ok || !item.IsAvailable {
			return nil, order.ErrDeadItem
		}
		if item.PriceCents != cartItem.PriceCents || item.Currency != cartItem.Currency || item.Name != cartItem.Name {
			return nil, order.ErrPriceMoved
		}
		if item.BranchID != cartSnapshot.BranchID || item.RestaurantID <= 0 {
			return nil, order.ErrBranchChanged
		}
		if restaurantID == 0 {
			restaurantID = item.RestaurantID
		} else if item.RestaurantID != restaurantID {
			return nil, order.ErrBranchChanged
		}
		items = append(items, order.OrderItem{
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
		return nil, order.ErrRateUnavailable
	}

	input := order.CreateInput{
		UserID: userID, BranchID: cartSnapshot.BranchID, RestaurantID: restaurantID,
		IdempotencyKey: key, Items: items, Total: total, Currency: base,
		DeliveryAddress: address,
	}
	if charge != base {
		rate, err := s.rates.Latest(ctx, charge)
		if err != nil {
			return nil, order.ErrRateUnavailable
		}
		amountMinor, err := currency.Convert(total, base, charge, rate)
		if err != nil || amountMinor <= 0 {
			return nil, order.ErrRateUnavailable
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

func (s *OrderService) Get(ctx context.Context, userID, orderID int64) (*order.Order, error) {
	return s.store.Get(ctx, userID, orderID)
}

func (s *OrderService) Cancel(ctx context.Context, userID, orderID int64) (*order.Order, error) {
	return s.store.Cancel(ctx, userID, orderID)
}

func (s *OrderService) RestaurantList(ctx context.Context, restaurantID int64, status string) ([]order.Order, error) {
	return s.store.ListRestaurant(ctx, restaurantID, status)
}

func (s *OrderService) RestaurantGet(ctx context.Context, restaurantID, orderID int64) (*order.Order, error) {
	return s.store.GetForRestaurant(ctx, restaurantID, orderID)
}

func (s *OrderService) RestaurantTransition(ctx context.Context, restaurantID, orderID int64, next order.OrderStatus) (*order.Order, error) {
	return s.store.RestaurantTransition(ctx, restaurantID, orderID, next)
}

func (s *OrderService) Rates(ctx context.Context) ([]currency.Rate, []string) {
	return s.rates.QuoteAll(ctx)
}

func (s *OrderService) BaseCurrency() string {
	return s.base
}
