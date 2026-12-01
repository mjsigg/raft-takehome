package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

func TestFindBranchesGeoapify(t *testing.T) {
	saved := geoapifyRetryWait
	geoapifyRetryWait = time.Millisecond
	t.Cleanup(func() { geoapifyRetryWait = saved })

	var flaky atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/place-details" {
			switch r.URL.Query().Get("id") {
			case "near":
				w.Write([]byte(`{"features":[{"properties":{"datasource":{"raw":{"opening_hours":"Mo-Su 06:00-20:00"}}}}]}`))
			default:
				w.WriteHeader(http.StatusBadGateway)
			}
			return
		}
		switch r.URL.Query().Get("name") {
		case "Flaky Cafe":
			if flaky.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Write([]byte(`{"features":[{"properties":{"place_id":"flaky","name":"Flaky Cafe","formatted":"Flaky Cafe, 1 Main St, United States of America","lat":29.43,"lon":-98.49}}]}`))
		case "Broken Diner":
			w.WriteHeader(http.StatusBadGateway)
		case "Subway":
			// A loose match, a farther branch, the nearest branch, and one outside the radius.
			w.Write([]byte(`{"features":[
				{"properties":{"name":"Subwayne","lat":29.421,"lon":-98.49}},
				{"properties":{"name":"Subway","lat":29.50,"lon":-98.49}},
				{"properties":{"place_id":"near","name":"Subway","formatted":"Subway, 2 Near St","lat":29.43,"lon":-98.49}},
				{"properties":{"name":"Subway","lat":41.88,"lon":-87.63}}]}`))
		default:
			w.Write([]byte(`{"features":[]}`))
		}
	}))
	defer server.Close()
	start := deals.Coords{Lat: 29.42, Lon: -98.49}
	limits := GeoapifyLimits{BaseURL: server.URL, APIKey: "secret-key", Timeout: time.Second}

	found, err := FindBranchesGeoapify(context.Background(), start, 25_000, []string{"Flaky Cafe", "Broken Diner", "Subway", "Nowhere Grill", "KFC"}, limits)
	var incomplete *IncompleteSearch
	if !errors.As(err, &incomplete) || strings.Join(incomplete.Unanswered, ",") != "Broken Diner" {
		t.Fatalf("err = %v", err)
	}
	if len(found) != 2 || found["Flaky Cafe"].Address != "1 Main St" || found["Subway"].Address != "2 Near St" {
		t.Fatalf("found = %+v", found)
	}
	// Hours come from the details request. When it fails, the location is kept, unchecked.
	if got := found["Subway"]; got.OpeningHours != "Mo-Su 06:00-20:00" || !got.HoursChecked {
		t.Fatalf("hours = %+v", got)
	}
	if got := found["Flaky Cafe"]; got.OpeningHours != "" || got.HoursChecked {
		t.Fatalf("failed hours = %+v", got)
	}

	// An unreachable server must not put the key in the error.
	limits.BaseURL = "http://127.0.0.1:1"
	if _, err := FindBranchesGeoapify(context.Background(), start, 25_000, []string{"Subway"}, limits); err == nil || strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("err = %v", err)
	}
}

func TestFindBranchesGeoapifyStopsAtItsTimeLimit(t *testing.T) {
	saved := geoapifyBudget
	geoapifyBudget = 900 * time.Millisecond
	t.Cleanup(func() { geoapifyBudget = saved })
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") == "Quick Cafe" {
			w.Write([]byte(`{"features":[{"properties":{"name":"Quick Cafe","lat":29.43,"lon":-98.49}}]}`))
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	names := []string{"Quick Cafe"}
	for i := range 40 {
		names = append(names, fmt.Sprintf("Stuck Diner %d", i))
	}
	began := time.Now()
	found, err := FindBranchesGeoapify(context.Background(), deals.Coords{Lat: 29.42, Lon: -98.49}, 25_000, names,
		GeoapifyLimits{BaseURL: server.URL, APIKey: "k", Timeout: 30 * time.Second})
	var incomplete *IncompleteSearch
	if took := time.Since(began); took > 3*time.Second || !errors.As(err, &incomplete) || len(incomplete.Unanswered) != 40 {
		t.Fatalf("took %v, err %v", took, err)
	}
	if _, ok := found["Quick Cafe"]; !ok {
		t.Fatalf("a finished search was dropped: %v", found)
	}
	// Names that never got sent must not have reserved slots that delay the next search.
	waited := time.Now()
	if err := waitForGeoapifySlot(context.Background()); err != nil || time.Since(waited) > time.Second {
		t.Fatalf("next search waited %v: %v", time.Since(waited), err)
	}
}
