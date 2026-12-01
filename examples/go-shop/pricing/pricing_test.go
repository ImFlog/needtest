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

func TestRoundTo(t *testing.T) {
	if got := RoundTo(1234, 100); got != 1200 {
		t.Errorf("RoundTo(1234, 100) = %d, want 1200", got)
	}
}
