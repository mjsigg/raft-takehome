package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// LocalBusinessLead is a business found near a point, to be checked for an offer. It is a
// lead only: nothing says it has one, or that it is independently owned.
type LocalBusinessLead struct {
	Name              string        `json:"name"`
	Category          string        `json:"category"`
	Address           string        `json:"address,omitempty"`
	Phone             string        `json:"phone,omitempty"`
	OpeningHours      string        `json:"opening_hours,omitempty"`
	WebsiteURL        string        `json:"website_url,omitempty"`
	Socials           deals.Socials `json:"socials,omitempty"`
	Coords            deals.Coords  `json:"coords"`
	AlreadyRegistered bool          `json:"already_registered"`
}

const (
	defaultScanRadiusMeters = 10_000
	maxScanRadiusMeters     = 16_000
	// One request returns up to this many places. Geoapify charges one credit per 20.
	scanPlacesRequested = 100
	scanMaxResponse     = 4 * 1024 * 1024
)

// Geoapify's place categories for each of the app's categories.
var scanCategories = map[string]string{
	"food_drink": "catering",
	"retail":     "commercial",
	"service":    "service",
	"attraction": "tourism,entertainment",
	"all":        "catering,commercial,service,tourism,entertainment",
}

// ScanArea returns nearby businesses that list a website or social page. Places marked with
// a brand, or whose name appears more than once, are taken to be chains and left out. That
// misses some chains.
func ScanArea(ctx context.Context, center deals.Coords, radiusMeters int, category string, limit int, limits GeoapifyLimits) ([]LocalBusinessLead, error) {
	if radiusMeters <= 0 {
		radiusMeters = defaultScanRadiusMeters
	}
	radiusMeters = min(radiusMeters, maxScanRadiusMeters)
	if limit <= 0 {
		limit = 50
	}
	categories, ok := scanCategories[strings.ToLower(strings.TrimSpace(category))]
	if !ok {
		categories = scanCategories["all"]
	}
	point := strconv.FormatFloat(center.Lon, 'f', 6, 64) + "," + strconv.FormatFloat(center.Lat, 'f', 6, 64)
	query := url.Values{
		"categories": {categories},
		"filter":     {fmt.Sprintf("circle:%s,%d", point, radiusMeters)},
		"bias":       {"proximity:" + point},
		"limit":      {strconv.Itoa(scanPlacesRequested)},
		"apiKey":     {limits.APIKey},
	}
	client := &http.Client{Timeout: limits.Timeout}
	body, err := geoapifyRequest(ctx, client, strings.TrimRight(limits.BaseURL, "/")+"/v2/places?"+query.Encode(), false, scanMaxResponse)
	if err != nil {
		return nil, fmt.Errorf("shop search: %w", err)
	}
	return parseScanPlaces(body, category, limit)
}

type scanPlace struct {
	Name         string   `json:"name"`
	Formatted    string   `json:"formatted"`
	Line2        string   `json:"address_line2"`
	Lat          float64  `json:"lat"`
	Lon          float64  `json:"lon"`
	Categories   []string `json:"categories"`
	Website      string   `json:"website"`
	OpeningHours string   `json:"opening_hours"`
	Brand        string   `json:"brand"`
	Datasource   struct {
		Raw map[string]any `json:"raw"`
	} `json:"datasource"`
}

// tag reads an OpenStreetMap tag. Tags are not always strings.
func (p scanPlace) tag(names ...string) string {
	for _, name := range names {
		if value, ok := p.Datasource.Raw[name].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func parseScanPlaces(body []byte, requested string, limit int) ([]LocalBusinessLead, error) {
	var parsed struct {
		Features []struct {
			Properties scanPlace `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode shop search: %w", err)
	}
	named := map[string]int{}
	for _, f := range parsed.Features {
		named[nameKey(f.Properties.Name)]++
	}
	leads := []LocalBusinessLead{}
	for _, f := range parsed.Features {
		p := f.Properties
		name := strings.TrimSpace(p.Name)
		if name == "" || named[nameKey(name)] > 1 || p.Brand != "" || p.tag("brand", "brand:wikidata") != "" {
			continue
		}
		coords, err := deals.ParseCoords(p.Lat, p.Lon)
		if err != nil {
			continue
		}
		var website string
		if raw := firstNonEmpty(p.Website, p.tag("website", "contact:website", "url")); raw != "" {
			if !strings.HasPrefix(strings.ToLower(raw), "http://") && !strings.HasPrefix(strings.ToLower(raw), "https://") {
				raw = "https://" + raw
			}
			if u, err := ParsePublicSourceURL(raw); err == nil {
				website = u.String()
			}
		}
		socials := deals.Socials{
			Facebook:  NormalizeSocialURL("facebook", p.tag("contact:facebook", "facebook")),
			Instagram: NormalizeSocialURL("instagram", p.tag("contact:instagram", "instagram")),
			X:         NormalizeSocialURL("x", p.tag("contact:x", "x", "contact:twitter", "twitter")),
		}
		// A "website" that is a social page is kept as the social page.
		if u, err := url.Parse(website); err == nil {
			switch strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") {
			case "facebook.com":
				socials.Facebook, website = firstNonEmpty(socials.Facebook, website), ""
			case "instagram.com":
				socials.Instagram, website = firstNonEmpty(socials.Instagram, website), ""
			}
		}
		if website == "" && socials.Facebook == "" && socials.Instagram == "" && socials.X == "" {
			continue
		}
		leads = append(leads, LocalBusinessLead{
			Name:         name,
			Category:     scanCategory(requested, p.Categories),
			Address:      strings.TrimSuffix(firstNonEmpty(p.Line2, strings.TrimPrefix(p.Formatted, name+", ")), ", United States of America"),
			Phone:        p.tag("phone", "contact:phone"),
			OpeningHours: firstNonEmpty(p.OpeningHours, p.tag("opening_hours")),
			WebsiteURL:   website,
			Socials:      socials,
			Coords:       coords,
		})
		if len(leads) >= limit {
			break
		}
	}
	return leads, nil
}

// scanCategory is the requested category, or for a search of everything, the place's own.
func scanCategory(requested string, categories []string) string {
	switch deals.Category(requested) {
	case deals.CategoryFoodDrink, deals.CategoryRetail, deals.CategoryService, deals.CategoryAttraction:
		return requested
	}
	for _, c := range categories {
		switch top, _, _ := strings.Cut(c, "."); top {
		case "catering":
			return string(deals.CategoryFoodDrink)
		case "commercial":
			return string(deals.CategoryRetail)
		case "service":
			return string(deals.CategoryService)
		case "tourism", "entertainment":
			return string(deals.CategoryAttraction)
		}
	}
	return string(deals.CategoryRetail)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
