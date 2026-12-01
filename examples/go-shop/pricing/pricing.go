// Package pricing holds price arithmetic. Amounts are in cents.
package pricing

// TaxRatePercent is the tax rate applied to every order.
const TaxRatePercent = 20

// Discount returns price reduced by pct percent.
func Discount(price, pct int) int {
	return price - price*pct/100
}

// Tax returns the tax due on amount.
func Tax(amount int) int {
	return amount * TaxRatePercent / 100
}

// RoundTo rounds amount down to a multiple of step.
func RoundTo(amount, step int) int {
	return amount - amount%step
}
