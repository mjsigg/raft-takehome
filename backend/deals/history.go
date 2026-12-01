package deals

// HistoryStrength says how many calendar years a business has an active listing on record.
// It rates the saved history only: not the offer, and not whether it will be honored.
type HistoryStrength string

const (
	HistoryNone   HistoryStrength = "" // no active listing on record
	HistoryLow    HistoryStrength = "low"
	HistoryMedium HistoryStrength = "medium"
	HistoryHigh   HistoryStrength = "high"
)

// HistoryStrengthFor takes distinct years. They need not be consecutive.
func HistoryStrengthFor(years []int) HistoryStrength {
	switch n := len(years); {
	case n >= 3:
		return HistoryHigh
	case n == 2:
		return HistoryMedium
	case n == 1:
		return HistoryLow
	default:
		return HistoryNone
	}
}
