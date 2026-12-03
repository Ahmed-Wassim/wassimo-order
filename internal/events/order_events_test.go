package events

import "testing"

func TestOrderEventType(t *testing.T) {
	cases := map[string]string{
		"accepted":  EventOrderAccepted,
		"rejected":  EventOrderRejected,
		"preparing": EventOrderPreparing,
		"ready":     EventOrderReady,
	}
	for status, want := range cases {
		got, ok := OrderEventType(status)
		if !ok || got != want {
			t.Errorf("OrderEventType(%q) = %q, %v; want %q, true", status, got, ok, want)
		}
	}
	for _, status := range []string{"pending", "paid", "cancelled", ""} {
		if got, ok := OrderEventType(status); ok {
			t.Errorf("OrderEventType(%q) = %q, true; want no event", status, got)
		}
	}
}
