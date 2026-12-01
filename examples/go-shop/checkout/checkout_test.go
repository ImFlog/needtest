package checkout

import (
	"testing"

	"example.com/goshop/cart"
)

func TestCheckout(t *testing.T) {
	items := []cart.Item{{Price: 500, Qty: 2}}
	if got := Checkout(items, 50); got != 600 {
		t.Errorf("Checkout = %d, want 600", got)
	}
}
