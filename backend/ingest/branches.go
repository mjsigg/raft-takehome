package ingest

import (
	"regexp"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
)

// Branch is a place whose name matches a business. A name match does not show that the
// branch honors the business's offer.
type Branch struct {
	Name    string
	Address string
	// OpeningHours is OpenStreetMap's text as written. Nothing here interprets it.
	OpeningHours string
	// HoursChecked means the hours were asked for, so empty means none are listed.
	HoursChecked bool
	Coords       deals.Coords
	// placeID is the Geoapify id used to ask for hours.
	placeID string
	// RetrievedAt is set for a saved place. It is zero for one just found.
	RetrievedAt time.Time
}

// Words that listings add after a brand name and map data often leaves out.
var genericNameSuffix = regexp.MustCompile(`(?i)\s+(restaurants?|grill\s*(&|and)\s*bar|bar\s*(&|and)\s*grill|stores?)$`)

var nameNoise = regexp.MustCompile(`[^a-z0-9]+`)

// nameKey is a name with case, apostrophes and punctuation removed.
func nameKey(name string) string {
	s := strings.ToLower(strings.NewReplacer("'", "", "’", "", "&", " and ").Replace(name))
	return strings.TrimSpace(nameNoise.ReplaceAllString(s, " "))
}

func searchName(business string) string {
	return strings.TrimSpace(genericNameSuffix.ReplaceAllString(strings.TrimSpace(business), ""))
}
