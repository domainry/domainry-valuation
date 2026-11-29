package money

type Line struct {
	UnitCents           int64
	Quantity            int
	DiscountBasisPoints int
}

// TotalCents returns the total after applying each line's discount.
func TotalCents(lines []Line) int64 {
	var total int64
	for _, line := range lines {
		subtotal := line.UnitCents * int64(line.Quantity)
		discount := subtotal * int64(line.DiscountBasisPoints) / 100
		total += subtotal - discount
	}
	return total
}
