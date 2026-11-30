package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

var overpassEndpoints = []string{
	"https://overpass-api.de/api/interpreter",
	"https://overpass.kumi.systems/api/interpreter",
	"https://maps.mail.ru/osm/tools/overpass/api/interpreter",
}

// LocalBusinessLead is a small-business lead discovered via OSM Overpass with
// at least one public website or social handle ready for Jev/Claude screening.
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

// ScanOverpassArea queries OpenStreetMap Overpass for businesses within radiusMeters
// that expose a website or social contact tag so they can be fed into the pipeline.
func ScanOverpassArea(ctx context.Context, coords deals.Coords, radiusMeters int, category string, limit int) ([]LocalBusinessLead, error) {
	if radiusMeters <= 0 {
		radiusMeters = 10_000 // ~6.2 miles (fast indexed Overpass bbox)
	}
	if radiusMeters > 16_000 {
		radiusMeters = 16_000 // cap at ~10 miles so public Overpass stays fast
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 250 {
		limit = 250
	}

	query := buildOverpassQuery(coords, radiusMeters, category, limit)
	body, err := executeOverpassQuery(ctx, query)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Elements []struct {
			Lat    float64           `json:"lat"`
			Lon    float64           `json:"lon"`
			Center *struct {
				Lat float64 `json:"lat"`
				Lon float64 `json:"lon"`
			} `json:"center"`
			Tags map[string]string `json:"tags"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode overpass response: %w", err)
	}

	leads := make([]LocalBusinessLead, 0, len(parsed.Elements))
	seen := make(map[string]bool, len(parsed.Elements))
	for _, el := range parsed.Elements {
		name := strings.TrimSpace(el.Tags["name"])
		if name == "" {
			continue
		}
		lat, lon := el.Lat, el.Lon
		if lat == 0 && lon == 0 && el.Center != nil {
			lat, lon = el.Center.Lat, el.Center.Lon
		}
		c, err := deals.ParseCoords(lat, lon)
		if err != nil {
			continue
		}

		rawSite := firstNonEmpty(el.Tags["website"], el.Tags["contact:website"], el.Tags["url"])
		var cleanSite string
		if rawSite != "" {
			if !strings.HasPrefix(strings.ToLower(rawSite), "http://") && !strings.HasPrefix(strings.ToLower(rawSite), "https://") {
				rawSite = "https://" + rawSite
			}
			if u, err := ParsePublicSourceURL(rawSite); err == nil {
				cleanSite = u.String()
			}
		}

		socials := deals.Socials{
			Facebook:  firstNonEmpty(el.Tags["contact:facebook"], el.Tags["facebook"]),
			Instagram: firstNonEmpty(el.Tags["contact:instagram"], el.Tags["instagram"]),
			X:         firstNonEmpty(el.Tags["contact:twitter"], el.Tags["twitter"]),
		}
		if cleanSite == "" && socials.Facebook == "" && socials.Instagram == "" && socials.X == "" {
			continue
		}

		dedupeKey := strings.ToLower(name) + "|" + cleanSite
		if seen[dedupeKey] {
			continue
		}
		seen[dedupeKey] = true

		leads = append(leads, LocalBusinessLead{
			Name:         name,
			Category:     classifyOverpassCategory(el.Tags),
			Address:      formatOverpassAddress(el.Tags),
			Phone:        firstNonEmpty(el.Tags["phone"], el.Tags["contact:phone"]),
			OpeningHours: strings.TrimSpace(el.Tags["opening_hours"]),
			WebsiteURL:   cleanSite,
			Socials:      socials,
			Coords:       c,
		})
		if len(leads) >= limit {
			break
		}
	}
	return leads, nil
}

func buildOverpassQuery(coords deals.Coords, radiusMeters int, category string, limit int) string {
	filter := overpassTagFilter(category)
	latDelta := float64(radiusMeters) / 111_320.0
	lonDelta := float64(radiusMeters) / (111_320.0 * math.Max(0.2, math.Cos(coords.Lat*math.Pi/180.0)))
	bbox := fmt.Sprintf("(%.5f,%.5f,%.5f,%.5f)",
		coords.Lat-latDelta, coords.Lon-lonDelta,
		coords.Lat+latDelta, coords.Lon+lonDelta,
	)
	// Indexed bounding-box node+way query (much faster than around: great-circle scans).
	return fmt.Sprintf(`[out:json][timeout:15];
nw%s["name"]%s["website"];
out center tags %d;`, bbox, filter, limit)
}

func overpassTagFilter(category string) string {
	switch strings.TrimSpace(strings.ToLower(category)) {
	case "food_drink":
		return `["amenity"~"^(restaurant|cafe|fast_food|bar|pub|ice_cream|bakery)$"]`
	case "retail":
		return `["shop"]`
	case "service":
		return `["shop"~"^(hairdresser|beauty|barber|car_repair|dry_cleaning|laundry|optician|tailor)$"]`
	case "attraction":
		return `["tourism"~"^(museum|attraction|zoo|theme_park|aquarium|gallery)$"]`
	default:
		return `["amenity"~"^(restaurant|cafe|fast_food|bar|pub)$"]`
	}
}

func classifyOverpassCategory(tags map[string]string) string {
	if tags["tourism"] != "" {
		return string(deals.CategoryAttraction)
	}
	switch tags["shop"] {
	case "hairdresser", "beauty", "barber", "car_repair", "dry_cleaning", "laundry", "optician", "tailor":
		return string(deals.CategoryService)
	case "":
		// fall through
	default:
		return string(deals.CategoryRetail)
	}
	return string(deals.CategoryFoodDrink)
}

func formatOverpassAddress(tags map[string]string) string {
	street := strings.TrimSpace(strings.TrimSpace(tags["addr:housenumber"]) + " " + strings.TrimSpace(tags["addr:street"]))
	city := strings.TrimSpace(tags["addr:city"])
	state := strings.TrimSpace(tags["addr:state"])
	parts := make([]string, 0, 3)
	if street != "" {
		parts = append(parts, street)
	}
	if city != "" {
		parts = append(parts, city)
	}
	if state != "" {
		parts = append(parts, state)
	}
	return strings.Join(parts, ", ")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func executeOverpassQuery(ctx context.Context, query string) ([]byte, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	form := url.Values{"data": {query}}.Encode()
	var lastErr error

	for _, endpoint := range overpassEndpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", "raft-veterans-day-navigator/1.0")

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("overpass %s returned HTTP %d", endpoint, resp.StatusCode)
			continue
		}
		return body, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no overpass endpoints available")
	}
	return nil, lastErr
}
