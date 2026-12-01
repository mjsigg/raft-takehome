package ingest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestScanAreaKeepsLocalBusinessesToCheck(t *testing.T) {
	var asked string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("categories") + " " + r.URL.Query().Get("filter")
		w.Write([]byte(`{"features":[
			{"properties":{"name":"Corner Cafe","address_line2":"1 Main St, San Antonio, TX, United States of America","lat":29.43,"lon":-98.49,"website":"cornercafe.example.com","datasource":{"raw":{"phone":"210","seats":12}}}},
			{"properties":{"name":"Social Only","lat":29.43,"lon":-98.49,"website":"https://www.facebook.com/socialonly"}},
			{"properties":{"name":"Branded","lat":29.43,"lon":-98.49,"website":"https://branded.example.com","datasource":{"raw":{"brand":"Branded"}}}},
			{"properties":{"name":"Twice","lat":29.43,"lon":-98.49,"website":"https://a.example.com"}},
			{"properties":{"name":"Twice","lat":29.44,"lon":-98.49,"website":"https://b.example.com"}},
			{"properties":{"name":"No Site","lat":29.43,"lon":-98.49}},
			{"properties":{"name":"Private","lat":29.43,"lon":-98.49,"website":"http://127.0.0.1/"}}]}`))
	}))
	defer server.Close()
	limits := GeoapifyLimits{BaseURL: server.URL, APIKey: "secret-key", Timeout: time.Second}
	leads, err := ScanArea(context.Background(), deals.Coords{Lat: 29.42, Lon: -98.49}, 99_000, "food_drink", 10, limits)
	if err != nil {
		t.Fatal(err)
	}
	if asked != "catering circle:-98.490000,29.420000,16000" {
		t.Fatalf("asked %q", asked)
	}
	if len(leads) != 2 || leads[0].Name != "Corner Cafe" || leads[0].WebsiteURL != "https://cornercafe.example.com/" ||
		leads[0].Phone != "210" || leads[0].Address != "1 Main St, San Antonio, TX" || leads[0].Category != "food_drink" {
		t.Fatalf("leads = %+v", leads)
	}
	if leads[1].Name != "Social Only" || leads[1].WebsiteURL != "" || leads[1].Socials.Facebook == "" {
		t.Fatalf("social lead = %+v", leads[1])
	}

	limits.BaseURL = "http://127.0.0.1:1"
	if _, err := ScanArea(context.Background(), deals.Coords{Lat: 29.42, Lon: -98.49}, 1000, "all", 10, limits); err == nil || strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("err = %v", err)
	}
}
