package deals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// HistoricalWeather summarizes 5-year historical Veterans Day (Nov 11) weather for an area.
type HistoricalWeather struct {
	AreaKey         string    `json:"area_key"`
	Label           string    `json:"label"`
	AvgHighF        float64   `json:"avg_high_f"`
	AvgLowF         float64   `json:"avg_low_f"`
	PrecipChancePct int       `json:"precip_chance_pct"`
	AvgPrecipIn     float64   `json:"avg_precip_in"`
	YearsSampled    int       `json:"years_sampled"`
	OutdoorFactor   float64   `json:"outdoor_factor"` // 0.65 (cold/wet) .. 1.0 (pleasant)
	Summary         string    `json:"summary"`
	FetchedAt       time.Time `json:"fetched_at"`
	// Days is each sampled November 11. It is empty for a cache saved without them.
	Days []WeatherDay `json:"days"`
}

// WeatherDay is one past November 11. PrecipIn is nil when no measurement was returned.
type WeatherDay struct {
	Year     int      `json:"year"`
	HighF    float64  `json:"high_f"`
	LowF     float64  `json:"low_f"`
	PrecipIn *float64 `json:"precip_in"`
}

// WetDayInches is the precipitation at which a day counts as wet.
const WetDayInches = 0.05

const openMeteoArchiveURL = "https://archive-api.open-meteo.com/v1/archive"

// GetOrFetchNov11Weather returns cached 5-year historical Nov 11 weather from Postgres, or
// fetches it on demand from Open-Meteo's free archive API and caches it.
func GetOrFetchNov11Weather(ctx context.Context, pool *pgxpool.Pool, areaKey, label string, coords Coords, currentYear int) (HistoricalWeather, error) {
	key := strings.ToLower(strings.TrimSpace(areaKey))
	if key == "" {
		key = fmt.Sprintf("%.2f,%.2f", coords.Lat, coords.Lon)
	}
	var cached *HistoricalWeather
	if pool != nil {
		var w HistoricalWeather
		err := pool.QueryRow(ctx, `
			SELECT area_key, label, avg_high_f, avg_low_f, precip_chance_pct, avg_precip_in, years_sampled, summary, fetched_at, days
			FROM area_weather
			WHERE area_key = $1`, key).Scan(
			&w.AreaKey, &w.Label, &w.AvgHighF, &w.AvgLowF, &w.PrecipChancePct,
			&w.AvgPrecipIn, &w.YearsSampled, &w.Summary, &w.FetchedAt, &w.Days,
		)
		if err == nil {
			w.OutdoorFactor = computeOutdoorFactor(w.AvgHighF, w.PrecipChancePct)
			if len(w.Days) > 0 {
				return w, nil
			}
			// Saved before each year was kept: read again, and fall back to this.
			cached = &w
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return HistoricalWeather{}, err
		}
	}

	w, err := fetchOpenMeteoNov11(ctx, nil, key, label, coords, currentYear)
	if err != nil {
		if cached != nil {
			return *cached, nil
		}
		return HistoricalWeather{}, err
	}

	if pool != nil {
		_, _ = pool.Exec(ctx, `
			INSERT INTO area_weather (area_key, label, lat, lon, avg_high_f, avg_low_f, precip_chance_pct, avg_precip_in, years_sampled, summary, fetched_at, days)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (area_key) DO UPDATE SET
				label = EXCLUDED.label,
				avg_high_f = EXCLUDED.avg_high_f,
				avg_low_f = EXCLUDED.avg_low_f,
				precip_chance_pct = EXCLUDED.precip_chance_pct,
				avg_precip_in = EXCLUDED.avg_precip_in,
				years_sampled = EXCLUDED.years_sampled,
				summary = EXCLUDED.summary,
				fetched_at = EXCLUDED.fetched_at,
				days = EXCLUDED.days`,
			w.AreaKey, w.Label, coords.Lat, coords.Lon, w.AvgHighF, w.AvgLowF,
			w.PrecipChancePct, w.AvgPrecipIn, w.YearsSampled, w.Summary, w.FetchedAt, w.Days,
		)
	}
	return w, nil
}

func fetchOpenMeteoNov11(ctx context.Context, client *http.Client, areaKey, label string, coords Coords, currentYear int) (HistoricalWeather, error) {
	endYear := currentYear - 1
	if endYear < 2021 {
		endYear = 2025
	}
	startYear := endYear - 4

	u := fmt.Sprintf(
		"%s?latitude=%.4f&longitude=%.4f&start_date=%d-11-11&end_date=%d-11-11&daily=temperature_2m_max,temperature_2m_min,precipitation_sum&temperature_unit=fahrenheit&precipitation_unit=inch&timezone=auto",
		openMeteoArchiveURL, coords.Lat, coords.Lon, startYear, endYear,
	)
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return HistoricalWeather{}, err
	}
	req.Header.Set("User-Agent", "raft-veterans-day-navigator/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return HistoricalWeather{}, fmt.Errorf("open-meteo request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HistoricalWeather{}, fmt.Errorf("open-meteo returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return HistoricalWeather{}, fmt.Errorf("read open-meteo: %w", err)
	}

	var payload struct {
		Daily struct {
			Time   []string   `json:"time"`
			MaxF   []*float64 `json:"temperature_2m_max"`
			MinF   []*float64 `json:"temperature_2m_min"`
			Precip []*float64 `json:"precipitation_sum"`
		} `json:"daily"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return HistoricalWeather{}, fmt.Errorf("decode open-meteo: %w", err)
	}

	var sumHigh, sumLow, sumPrecip float64
	var samples, wetDays int
	days := []WeatherDay{}
	for i, day := range payload.Daily.Time {
		if !strings.HasSuffix(day, "-11-11") {
			continue
		}
		if i >= len(payload.Daily.MaxF) || i >= len(payload.Daily.MinF) || i >= len(payload.Daily.Precip) {
			continue
		}
		if payload.Daily.MaxF[i] == nil || payload.Daily.MinF[i] == nil {
			continue
		}
		samples++
		sumHigh += *payload.Daily.MaxF[i]
		sumLow += *payload.Daily.MinF[i]
		var p float64
		if payload.Daily.Precip[i] != nil {
			p = *payload.Daily.Precip[i]
		}
		sumPrecip += p
		if date, err := time.Parse("2006-01-02", day); err == nil {
			days = append(days, WeatherDay{Year: date.Year(), HighF: *payload.Daily.MaxF[i], LowF: *payload.Daily.MinF[i], PrecipIn: payload.Daily.Precip[i]})
		}
		if p >= WetDayInches {
			wetDays++
		}
	}
	if samples == 0 {
		return HistoricalWeather{}, fmt.Errorf("open-meteo returned no Nov 11 samples")
	}

	avgHigh := math.Round((sumHigh/float64(samples))*10) / 10
	avgLow := math.Round((sumLow/float64(samples))*10) / 10
	avgPrecip := math.Round((sumPrecip/float64(samples))*100) / 100
	precipPct := int(math.Round(float64(wetDays) * 100.0 / float64(samples)))
	outdoor := computeOutdoorFactor(avgHigh, precipPct)

	tempDesc := "Mild"
	switch {
	case avgHigh >= 75:
		tempDesc = "Warm"
	case avgHigh < 48:
		tempDesc = "Cold"
	case avgHigh < 60:
		tempDesc = "Cool"
	}
	rainDesc := "mostly dry"
	switch {
	case precipPct >= 50:
		rainDesc = "frequently wet"
	case precipPct >= 25:
		rainDesc = "occasional rain"
	}

	return HistoricalWeather{
		AreaKey:         areaKey,
		Label:           label,
		AvgHighF:        avgHigh,
		AvgLowF:         avgLow,
		PrecipChancePct: precipPct,
		AvgPrecipIn:     avgPrecip,
		YearsSampled:    samples,
		OutdoorFactor:   outdoor,
		Summary:         fmt.Sprintf("%s & %s (avg %.0f°F / %.0f°F · %d%% rain over %d yrs)", tempDesc, rainDesc, avgHigh, avgLow, precipPct, samples),
		FetchedAt:       time.Now().UTC(),
		Days:            days,
	}, nil
}

func computeOutdoorFactor(avgHighF float64, precipChancePct int) float64 {
	f := 1.0
	if avgHighF < 45 {
		f -= 0.15
	} else if avgHighF < 55 {
		f -= 0.07
	}
	if precipChancePct >= 50 {
		f -= 0.20
	} else if precipChancePct >= 25 {
		f -= 0.10
	}
	if f < 0.65 {
		f = 0.65
	}
	return math.Round(f*100) / 100
}
