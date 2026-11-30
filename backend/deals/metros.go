package deals

import (
	"errors"
	"fmt"
	"strings"
)

type MetroID string

const (
	MetroSanAntonio MetroID = "san-antonio"
	MetroSanDiego   MetroID = "san-diego"
	MetroNorfolk    MetroID = "norfolk"
)

var ErrUnsupportedMetro = errors.New("unsupported metro")

// Metro is a supported metropolitan area in the Veterans Day Planner & Navigator.
type Metro struct {
	ID          MetroID `json:"id"`
	Name        string  `json:"name"`
	State       string  `json:"state"`
	Coords      Coords  `json:"coords"`
	Timezone    string  `json:"timezone"`
	DefaultZoom int     `json:"default_zoom"`
}

var supportedMetros = []Metro{
	{
		ID:          MetroSanAntonio,
		Name:        "San Antonio",
		State:       "TX",
		Coords:      Coords{Lat: 29.4241, Lon: -98.4936},
		Timezone:    "America/Chicago",
		DefaultZoom: 12,
	},
	{
		ID:          MetroSanDiego,
		Name:        "San Diego",
		State:       "CA",
		Coords:      Coords{Lat: 32.7157, Lon: -117.1611},
		Timezone:    "America/Los_Angeles",
		DefaultZoom: 12,
	},
	{
		ID:          MetroNorfolk,
		Name:        "Norfolk",
		State:       "VA",
		Coords:      Coords{Lat: 36.8508, Lon: -76.2859},
		Timezone:    "America/New_York",
		DefaultZoom: 12,
	},
}

// AllMetros returns a copy of all supported metros for UI selection and map framing.
func AllMetros() []Metro {
	out := make([]Metro, len(supportedMetros))
	copy(out, supportedMetros)
	return out
}

// ParseMetro validates a raw metro identifier against the supported domain catalog.
func ParseMetro(raw string) (Metro, error) {
	id := MetroID(strings.TrimSpace(strings.ToLower(raw)))
	for _, m := range supportedMetros {
		if m.ID == id {
			return m, nil
		}
	}
	return Metro{}, fmt.Errorf("%w: %q (supported: %s, %s, %s)",
		ErrUnsupportedMetro, raw, MetroSanAntonio, MetroSanDiego, MetroNorfolk)
}
