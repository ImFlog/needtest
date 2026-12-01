package cart

import "testing"

func TestTotal(t *testing.T) {
	items := []Item{{Price: 400, Qty: 2}, {Price: 200, Qty: 1}}
	if got := Total(items); got != 1200 {
		t.Errorf("Total = %d, want 1200", got)
	}
}

func TestCount(t *testing.T) {
	items := []Item{{Price: 400, Qty: 2}, {Price: 200, Qty: 1}}
	if got := Count(items); got != 3 {
		t.Errorf("Count(items) = %d, want 3", got)
	}
}
