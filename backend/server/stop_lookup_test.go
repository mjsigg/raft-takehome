package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"github.com/mjsigg/raft-takehome/backend/deals"
	"github.com/mjsigg/raft-takehome/backend/ingest"
)

func TestFindStopBranchesSearchesOnlyWhatIsMissing(t *testing.T) {
	start := deals.Coords{Lat: 29.42, Lon: -98.49}
	deal := func(name string, scope deals.Scope, at deals.Coords) deals.NavigatorDeal {
		return deals.NavigatorDeal{BusinessID: deals.BusinessID(name), BusinessName: name, Scope: scope,
			Category: deals.CategoryFoodDrink, Status: deals.StatusActive, OfferSummary: "Free coffee", Coords: at}
	}
	near, far := deals.Coords{Lat: 29.43, Lon: -98.49}, deals.Coords{Lat: 41.88, Lon: -87.63}
	branch := ingest.Branch{Coords: near}
	for name, tc := range map[string]struct {
		candidates   []deals.NavigatorDeal
		saved        map[string]ingest.Branch
		searched     map[string]bool
		searchFails  bool
		wantSearched string
		wantPlaces   int
		wantPartial  bool
		wantErr      bool
	}{
		"a saved location needs no search":       {candidates: []deals.NavigatorDeal{deal("Here", deals.ScopeLocal, near)}},
		"a far local business is not searched":   {candidates: []deals.NavigatorDeal{deal("Away", deals.ScopeLocal, far)}},
		"a far chain location is looked up near": {candidates: []deals.NavigatorDeal{deal("Chain", deals.ScopeNationalFranchise, far)}, wantSearched: "Chain", wantPlaces: 1},
		"only unanswered names are searched": {candidates: []deals.NavigatorDeal{deal("Old", deals.ScopeNationalFranchise, deals.Coords{}), deal("New", deals.ScopeNationalFranchise, deals.Coords{})},
			saved: map[string]ingest.Branch{"Old": branch}, searched: map[string]bool{"Old": true}, wantSearched: "New", wantPlaces: 2},
		"a failed search keeps saved places": {candidates: []deals.NavigatorDeal{deal("Old", deals.ScopeNationalFranchise, deals.Coords{}), deal("New", deals.ScopeNationalFranchise, deals.Coords{})},
			saved: map[string]ingest.Branch{"Old": branch}, searchFails: true, wantSearched: "New,Old", wantPlaces: 1, wantPartial: true, wantErr: true},
		"a failed search with nothing saved": {candidates: []deals.NavigatorDeal{deal("New", deals.ScopeNationalFranchise, deals.Coords{})}, searchFails: true, wantSearched: "New", wantErr: true},
	} {
		var searched []string
		kept := false
		store := placeStore{
			saved: func(context.Context, deals.Coords, []string) (map[string]ingest.Branch, map[string]bool, error) {
				return tc.saved, tc.searched, nil
			},
			keep: func(context.Context, deals.Coords, []string, map[string]ingest.Branch) error { kept = true; return nil },
		}
		places, err := findStopBranches(context.Background(), ai.ItineraryRequest{Start: &start}, tc.candidates, store,
			func(_ context.Context, _ deals.Coords, names []string) (map[string]ingest.Branch, error) {
				searched = names
				if tc.searchFails {
					return nil, errors.New("timed out")
				}
				return map[string]ingest.Branch{names[0]: branch}, nil
			})
		var partial *partialLookup
		if strings.Join(searched, ",") != tc.wantSearched || len(places) != tc.wantPlaces || (err != nil) != tc.wantErr ||
			errors.As(err, &partial) != tc.wantPartial || kept != (tc.wantSearched != "" && !tc.searchFails) {
			t.Errorf("%s: searched=%v places=%d err=%v kept=%v", name, searched, len(places), err, kept)
		}
	}
}
