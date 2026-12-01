package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// GeocodeResult is a resolved geographic center for a free-text area search.
type GeocodeResult struct {
	Query       string       `json:"query"`
	DisplayName string       `json:"display_name"`
	Coords      deals.Coords `json:"coords"`
}

const nominatimSearchURL = "https://nominatim.openstreetmap.org/search"

// GeocodeArea resolves a free-text city, ZIP code, or address into coordinates using
// OpenStreetMap Nominatim (zero API key required).
func GeocodeArea(ctx context.Context, query string) (GeocodeResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return GeocodeResult{}, fmt.Errorf("%w: query is required", deals.ErrInvalidInput)
	}
	u, err := url.Parse(nominatimSearchURL)
	if err != nil {
		return GeocodeResult{}, err
	}
	params := u.Query()
	params.Set("format", "json")
	params.Set("limit", "1")
	params.Set("q", q)
	u.RawQuery = params.Encode()

	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return GeocodeResult{}, err
	}
	req.Header.Set("User-Agent", "raft-veterans-day-navigator/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return GeocodeResult{}, fmt.Errorf("geocode request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return GeocodeResult{}, fmt.Errorf("geocode service returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return GeocodeResult{}, fmt.Errorf("read geocode response: %w", err)
	}

	var hits []struct {
		Lat         string `json:"lat"`
		Lon         string `json:"lon"`
		DisplayName string `json:"display_name"`
	}
	if err := json.Unmarshal(body, &hits); err != nil {
		return GeocodeResult{}, fmt.Errorf("decode geocode response: %w", err)
	}
	if len(hits) == 0 {
		return GeocodeResult{}, fmt.Errorf("%w: no location found for %q", deals.ErrInvalidInput, q)
	}

	lat, err := strconv.ParseFloat(hits[0].Lat, 64)
	if err != nil {
		return GeocodeResult{}, fmt.Errorf("invalid geocode latitude: %w", err)
	}
	lon, err := strconv.ParseFloat(hits[0].Lon, 64)
	if err != nil {
		return GeocodeResult{}, fmt.Errorf("invalid geocode longitude: %w", err)
	}
	coords, err := deals.ParseCoords(lat, lon)
	if err != nil {
		return GeocodeResult{}, err
	}
	return GeocodeResult{
		Query:       q,
		DisplayName: strings.TrimSpace(hits[0].DisplayName),
		Coords:      coords,
	}, nil
}
