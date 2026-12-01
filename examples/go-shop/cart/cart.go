// Package cart computes totals over the items of an order.
package cart

import "example.com/goshop/pricing"

// Item is one line of an order. Price is in cents.
type Item struct {
	Price int
	Qty   int
}

// Total returns the price of all items, tax included.
func Total(items []Item) int {
	sum := 0
	for _, it := range items {
		sum += it.Price * it.Qty
	}
	return sum + pricing.Tax(sum)
}

// Count returns the number of units in the order.
func Count(items []Item) int {
	n := 0
	for _, it := range items {
		n += it.Qty
	}
	return n
}
