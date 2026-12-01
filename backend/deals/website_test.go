package deals_test

import (
	"testing"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestParseBusinessAcceptsOnlyWebAddresses(t *testing.T) {
	for website, ok := range map[string]bool{
		"": true, "https://example.com/": true, "http://example.com": true,
		"javascript:alert(1)": false, "JavaScript:alert(1)": false, "data:text/html,x": false,
		"example.com": false, "https://": false,
	} {
		_, err := deals.ParseBusiness(deals.BusinessInput{ID: "shop", Name: "Shop", Scope: "local", Category: "retail", WebsiteURL: website})
		if (err == nil) != ok {
			t.Errorf("%q: err = %v, want accepted = %v", website, err, ok)
		}
	}
}
