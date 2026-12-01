-- +goose Up
-- Each sampled November 11, for the trip report. Empty rows are read again.
ALTER TABLE area_weather ADD COLUMN days JSONB NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE area_weather DROP COLUMN days;
