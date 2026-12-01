package server

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"github.com/mjsigg/raft-takehome/backend/ingest"
)

const tripSearchBusinesses = 60

// errNoLocationKey means names needed searching and there is no search to run.
var errNoLocationKey = errors.New("no Geoapify key is set")

// partialLookup means the search failed but some stops have saved locations to plan with.
type partialLookup struct{ err error }

func (p *partialLookup) Error() string { return p.err.Error() }
func (p *partialLookup) Unwrap() error { return p.err }

type placeStore struct {
	saved func(ctx context.Context, start deals.Coords, businesses []string) (map[string]ingest.Branch, map[string]bool, error)
	keep  func(ctx context.Context, start deals.Coords, businesses []string, found map[string]ingest.Branch) error
}

func databasePlaces(pool *pgxpool.Pool) placeStore {
	return placeStore{
		saved: func(ctx context.Context, start deals.Coords, names []string) (map[string]ingest.Branch, map[string]bool, error) {
			return ingest.SavedBranches(ctx, pool, start, ai.NearbyMeters, names)
		},
		keep: func(ctx context.Context, start deals.Coords, names []string, found map[string]ingest.Branch) error {
			return ingest.SaveBranchSearch(ctx, pool, start, names, found)
		},
	}
}

// findStopBranches locates the best-ranked businesses near the start. Stops with a saved
// location need nothing. Saved places come next, and only the names no recent search from
// about here answers for are searched. A nil search means none is configured.
func findStopBranches(ctx context.Context, req ai.ItineraryRequest, candidates []deals.NavigatorDeal, store placeStore,
	search func(context.Context, deals.Coords, []string) (map[string]ingest.Branch, error)) (map[string]ai.StopPlace, error) {
	ranked := ai.RankedStops(req, candidates)
	var names []string
	located := 0
	for _, stop := range ranked[:min(len(ranked), tripSearchBusinesses)] {
		if stop.Coords != (deals.Coords{}) {
			located++
			continue
		}
		names = append(names, stop.BusinessName)
	}
	places := map[string]ai.StopPlace{}
	add := func(found map[string]ingest.Branch) {
		for business, b := range found {
			place := ai.StopPlace{Address: b.Address, OpeningHours: b.OpeningHours, Coords: b.Coords}
			if !b.RetrievedAt.IsZero() {
				place.FoundOn = b.RetrievedAt.UTC().Format("2006-01-02")
			}
			places[business] = place
		}
	}

	var missing []string
	if len(names) > 0 {
		saved, searched, err := store.saved(ctx, *req.Start, names)
		if err != nil {
			// The saved places only avoid a search, so the search still runs without them.
			slog.Warn("saved places unavailable", "error", err)
		}
		add(saved)
		for _, name := range names {
			if !searched[name] {
				missing = append(missing, name)
			}
		}
	}
	slog.Info("trip stop locations", "with_saved_location", located, "from_saved_places", len(places), "to_search", len(missing))
	if len(missing) == 0 {
		return places, nil
	}

	if search == nil {
		if located+len(places) > 0 {
			return places, &partialLookup{errNoLocationKey}
		}
		return nil, errNoLocationKey
	}

	found, err := search(ctx, *req.Start, missing)
	// Only names that got an answer are recorded as searched.
	answered := missing
	var incomplete *ingest.IncompleteSearch
	switch {
	case errors.As(err, &incomplete):
		answered = slices.DeleteFunc(slices.Clone(missing), func(name string) bool { return slices.Contains(incomplete.Unanswered, name) })
	case err != nil:
		answered = nil
	}
	if len(answered) > 0 {
		if keepErr := store.keep(ctx, *req.Start, answered, found); keepErr != nil {
			slog.Warn("could not save found places", "error", keepErr)
		}
	}
	add(found)
	if err != nil {
		if located+len(places) > 0 {
			return places, &partialLookup{err}
		}
		return nil, err
	}
	return places, nil
}

// locationCredit is the attribution shown with found locations.
func locationCredit(geoapify bool) string {
	if geoapify {
		return "Powered by Geoapify · © OpenStreetMap contributors"
	}
	return "© OpenStreetMap contributors"
}
