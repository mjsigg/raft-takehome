-- +goose Up
-- On-demand 5-year historical Nov 11 weather cache per metro or searched area (Open-Meteo).
CREATE TABLE area_weather (
    area_key          TEXT PRIMARY KEY,
    label             TEXT NOT NULL,
    lat               DOUBLE PRECISION NOT NULL,
    lon               DOUBLE PRECISION NOT NULL,
    avg_high_f        DOUBLE PRECISION NOT NULL,
    avg_low_f         DOUBLE PRECISION NOT NULL,
    precip_chance_pct INTEGER NOT NULL,
    avg_precip_in     DOUBLE PRECISION NOT NULL,
    years_sampled     INTEGER NOT NULL,
    summary           TEXT NOT NULL,
    fetched_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS area_weather;
