package order

import "testing"

func TestAllowedTransitions(t *testing.T) {
	cases := []struct {
		from, next OrderStatus
		want       bool
	}{
		{OrderPending, OrderCancelled, true},
		{OrderPaid, OrderAccepted, true},
		{OrderPaid, OrderRejected, true},
		{OrderAccepted, OrderPreparing, true},
		{OrderPreparing, OrderReady, true},

		{OrderPending, OrderAccepted, false},
		{OrderPaid, OrderReady, false},
		{OrderAccepted, OrderReady, false},
		{OrderReady, OrderPreparing, false},
		{OrderCancelled, OrderAccepted, false},
		{OrderRejected, OrderAccepted, false},
	}
	for _, c := range cases {
		if got := allowed(c.from, c.next); got != c.want {
			t.Errorf("allowed(%s, %s) = %v, want %v", c.from, c.next, got, c.want)
		}
	}
}
