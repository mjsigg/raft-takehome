package deals

import "testing"

func TestHistoryStrengthFor(t *testing.T) {
	for _, tc := range []struct {
		years []int
		want  HistoryStrength
	}{
		{nil, HistoryNone},
		{[]int{2026}, HistoryLow},
		{[]int{2021, 2026}, HistoryMedium},
		{[]int{2020, 2021, 2026}, HistoryHigh},
		{[]int{2023, 2024, 2025, 2026}, HistoryHigh},
	} {
		if got := HistoryStrengthFor(tc.years); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.years, got, tc.want)
		}
	}
}
