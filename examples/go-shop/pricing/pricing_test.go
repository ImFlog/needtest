package pricing

import "testing"

func TestDiscount(t *testing.T) {
	if got := Discount(1000, 10); got != 900 {
		t.Errorf("Discount(1000, 10) = %d, want 900", got)
	}
}

func TestTax(t *testing.T) {
	if got := Tax(1000); got != 200 {
		t.Errorf("Tax(1000) = %d, want 200", got)
	}
}
