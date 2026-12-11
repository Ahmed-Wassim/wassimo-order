package order

type DeliveryAddress struct {
	RecipientName string   `json:"recipient_name"`
	Phone         string   `json:"phone"`
	Line1         string   `json:"line1"`
	Line2         string   `json:"line2,omitempty"`
	City          string   `json:"city"`
	Notes         string   `json:"notes,omitempty"`
	Lat           *float64 `json:"lat,omitempty"`
	Lng           *float64 `json:"lng,omitempty"`
}

func (a *DeliveryAddress) Validate() error {
	if a == nil || a.RecipientName == "" || a.Phone == "" || a.Line1 == "" || a.City == "" {
		return ErrBadAddress
	}
	if a.Lat != nil && (*a.Lat < -90 || *a.Lat > 90) {
		return ErrBadAddress
	}
	if a.Lng != nil && (*a.Lng < -180 || *a.Lng > 180) {
		return ErrBadAddress
	}
	return nil
}
