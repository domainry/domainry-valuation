package money

import "testing"

func TestTotalCentsWithoutDiscount(t *testing.T) {
	if got := TotalCents([]Line{{UnitCents: 125, Quantity: 2}}); got != 250 {
		t.Fatalf("TotalCents()=%d want 250", got)
	}
}
