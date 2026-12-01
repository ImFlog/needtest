// Package checkout prices a whole order.
package checkout

import (
	"example.com/goshop/cart"
	"example.com/goshop/pricing"
)

// Checkout returns the amount to pay for items after a discount.
func Checkout(items []cart.Item, discountPct int) int {
	return pricing.Discount(cart.Total(items), discountPct)
}
