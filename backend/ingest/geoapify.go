package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// GeoapifyLimits configures searches on Geoapify, whose data comes from OpenStreetMap.
type GeoapifyLimits struct {
	BaseURL string
	APIKey  string
	Timeout time.Duration
}

const (
	// The free plan allows 5 requests a second. This stays under it across all trips.
	geoapifySpacing = 250 * time.Millisecond
	// Enough requests in flight that slow answers do not hold back the pace above.
	geoapifyConcurrency = 20
	// A request slower than this is logged on its own.
	geoapifySlow             = 3 * time.Second
	geoapifyMaxResponseBytes = 512 * 1024
)

var geoapifyRetryWait = time.Second

// LookupTimeLimit is the longest a trip waits for location searches.
func LookupTimeLimit() time.Duration { return geoapifyBudget }

// geoapifyBudget is how long one trip waits for searches. What has finished by then is used,
// and the rest stay unsearched so a retry asks for only those.
var geoapifyBudget = 25 * time.Second

var geoapifyPace struct {
	sync.Mutex
	next time.Time
}

// waitForGeoapifySlot returns when this caller may send. A slot is taken only at the moment
// it is used, so a caller that gives up does not delay anyone later.
func waitForGeoapifySlot(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		geoapifyPace.Lock()
		now := time.Now()
		wait := geoapifyPace.next.Sub(now)
		if wait <= 0 {
			geoapifyPace.next = now.Add(geoapifySpacing)
		}
		geoapifyPace.Unlock()
		if wait <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// IncompleteSearch means some names got no answer. The branches returned with it are good,
// and the unanswered names must not be recorded as searched.
type IncompleteSearch struct {
	Unanswered []string
	Cause      error
}

func (e *IncompleteSearch) Error() string {
	return fmt.Sprintf("%d location searches failed: %v", len(e.Unanswered), e.Cause)
}
func (e *IncompleteSearch) Unwrap() error { return e.Cause }

type geoapifyStatus int

func (s geoapifyStatus) Error() string { return fmt.Sprintf("geoapify returned HTTP %d", int(s)) }

// A rejected key or a used-up quota fails every request the same way.
func (s geoapifyStatus) stopsAll() bool { return s == 401 || s == 403 }

// FindBranchesGeoapify returns the closest name-matched place for each business within
// radiusMeters of start. It makes one search request per business, and for each match a
// details request, because the search returns no opening hours. A failed details request
// keeps the location with its hours unchecked. No error it returns contains the key.
func FindBranchesGeoapify(ctx context.Context, start deals.Coords, radiusMeters int, businesses []string, limits GeoapifyLimits) (map[string]Branch, error) {
	began := time.Now()
	searchCtx, stop := context.WithTimeout(ctx, geoapifyBudget)
	defer stop()
	client := &http.Client{Timeout: limits.Timeout}
	found := map[string]Branch{}
	var (
		mu         sync.Mutex
		wg         sync.WaitGroup
		unanswered []string
		cause      error
	)
	slots := make(chan struct{}, geoapifyConcurrency)
	for _, business := range businesses {
		// Too short to match safely.
		if len(nameKey(searchName(business))) < 4 {
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		// The first send is paced here, one name at a time, so the best-ranked names go first
		// and are the ones answered if time runs out.
		turnErr := waitForGeoapifySlot(searchCtx)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			var branch Branch
			var ok bool
			err := turnErr
			if err == nil {
				branch, ok, err = geoapifyBranch(searchCtx, client, start, radiusMeters, business, limits)
			}
			if err == nil && ok {
				addGeoapifyHours(searchCtx, client, &branch, limits)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				unanswered = append(unanswered, business)
				var status geoapifyStatus
				if errors.As(err, &status) && status.stopsAll() {
					cause = err
					stop()
				} else if cause == nil {
					cause = err
				}
				return
			}
			if ok {
				found[business] = branch
			}
		}()
	}
	wg.Wait()
	hoursUnchecked := 0
	for _, b := range found {
		if !b.HoursChecked {
			hoursUnchecked++
		}
	}
	timedOut := errors.Is(searchCtx.Err(), context.DeadlineExceeded)
	slog.Info("geoapify branch search", "names", len(businesses), "found", len(found), "unanswered", len(unanswered),
		"hours_unchecked", hoursUnchecked, "ms", time.Since(began).Milliseconds(), "time_limit_reached", timedOut)
	if len(unanswered) > 0 {
		return found, &IncompleteSearch{Unanswered: unanswered, Cause: cause}
	}
	return found, nil
}

// geoapifyBranch searches for one business.
func geoapifyBranch(ctx context.Context, client *http.Client, start deals.Coords, radiusMeters int, business string, limits GeoapifyLimits) (Branch, bool, error) {
	point := strconv.FormatFloat(start.Lon, 'f', 6, 64) + "," + strconv.FormatFloat(start.Lat, 'f', 6, 64)
	query := url.Values{
		"name":   {searchName(business)},
		"type":   {"amenity"},
		"filter": {fmt.Sprintf("circle:%s,%d", point, radiusMeters)},
		"bias":   {"proximity:" + point},
		"limit":  {"5"},
		"format": {"geojson"},
		"apiKey": {limits.APIKey},
	}
	body, err := geoapifyRequest(ctx, client, strings.TrimRight(limits.BaseURL, "/")+"/v1/geocode/search?"+query.Encode(), true, geoapifyMaxResponseBytes)
	if err != nil {
		return Branch{}, false, err
	}
	return nearestGeoapifyBranch(body, start, radiusMeters, business)
}

// addGeoapifyHours fills in the usual opening hours OpenStreetMap lists, if any.
func addGeoapifyHours(ctx context.Context, client *http.Client, branch *Branch, limits GeoapifyLimits) {
	if branch.placeID == "" {
		return
	}
	query := url.Values{"id": {branch.placeID}, "features": {"details"}, "apiKey": {limits.APIKey}}
	body, err := geoapifyRequest(ctx, client, strings.TrimRight(limits.BaseURL, "/")+"/v2/place-details?"+query.Encode(), false, geoapifyMaxResponseBytes)
	if err != nil {
		slog.Warn("geoapify hours unavailable", "error", err)
		return
	}
	var parsed struct {
		Features []struct {
			Properties struct {
				OpeningHours string `json:"opening_hours"`
				Datasource   struct {
					Raw struct {
						OpeningHours string `json:"opening_hours"`
					} `json:"raw"`
				} `json:"datasource"`
			} `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		slog.Warn("geoapify hours unreadable", "error", err)
		return
	}
	branch.HoursChecked = true
	if len(parsed.Features) > 0 {
		p := parsed.Features[0].Properties
		branch.OpeningHours = strings.TrimSpace(firstNonEmpty(p.OpeningHours, p.Datasource.Raw.OpeningHours))
	}
}

// geoapifyRequest paces a request and tries once more after a temporary failure. hasTurn
// means the caller already waited for the first send.
func geoapifyRequest(ctx context.Context, client *http.Client, address string, hasTurn bool, maxBytes int64) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(geoapifyRetryWait):
			}
		}
		if attempt > 0 || !hasTurn {
			if err := waitForGeoapifySlot(ctx); err != nil {
				return nil, err
			}
		}
		sent := time.Now()
		body, err := geoapifyGet(ctx, client, address, maxBytes)
		if took := time.Since(sent); took >= geoapifySlow {
			// Only the kind of request is logged: the address holds the key and the searched area.
			kind := "search"
			if strings.Contains(address, "/place-details?") {
				kind = "hours"
			}
			slog.Info("geoapify slow request", "kind", kind, "ms", took.Milliseconds(), "ok", err == nil, "try", attempt+1)
		}
		if err == nil {
			return body, nil
		}
		lastErr = err
		var status geoapifyStatus
		if errors.As(err, &status) && status != http.StatusTooManyRequests && status < 500 {
			break
		}
	}
	return nil, lastErr
}

func geoapifyGet(ctx context.Context, client *http.Client, address string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("geoapify: could not build the request")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// url.Error repeats the address, which holds the key.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("geoapify request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, geoapifyStatus(resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func nearestGeoapifyBranch(body []byte, start deals.Coords, radiusMeters int, business string) (Branch, bool, error) {
	var parsed struct {
		Features []struct {
			Properties struct {
				PlaceID   string  `json:"place_id"`
				Name      string  `json:"name"`
				Formatted string  `json:"formatted"`
				Lat       float64 `json:"lat"`
				Lon       float64 `json:"lon"`
			} `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Branch{}, false, fmt.Errorf("decode geoapify response: %w", err)
	}
	want := nameKey(searchName(business))
	var best Branch
	bestMiles, ok := 0.0, false
	for _, f := range parsed.Features {
		p := f.Properties
		// The search also returns loose matches, so the name is checked here.
		place := nameKey(p.Name)
		if place != want && !strings.HasPrefix(place, want+" ") {
			continue
		}
		c, err := deals.ParseCoords(p.Lat, p.Lon)
		if err != nil {
			continue
		}
		miles := deals.DistanceMiles(start, c)
		if miles*1609.344 > float64(radiusMeters) || (ok && miles >= bestMiles) {
			continue
		}
		address := strings.TrimSuffix(strings.TrimPrefix(p.Formatted, p.Name+", "), ", United States of America")
		best, bestMiles, ok = Branch{Name: p.Name, Address: address, Coords: c, placeID: p.PlaceID}, miles, true
	}
	return best, ok, nil
}
