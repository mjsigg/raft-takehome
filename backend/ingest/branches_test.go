package ingest

import "testing"

func TestNamesCompareWithoutPunctuationOrGenericSuffix(t *testing.T) {
	for _, pair := range [][2]string{
		{"Chili’s Grill & Bar", "Chili's"},
		{"54th Street Grill and Bar", "54th street"},
		{"Denny's Restaurant", "Dennys"},
	} {
		if got, want := nameKey(searchName(pair[0])), nameKey(searchName(pair[1])); got != want {
			t.Errorf("%q = %q, %q = %q", pair[0], got, pair[1], want)
		}
	}
}
