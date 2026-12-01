-- +goose Up
-- A location found on OpenStreetMap has coordinates but often no full address, and can be
-- outside the supported metros. Coordinates are what a location requires.
ALTER TABLE locations DROP CONSTRAINT locations_metro_check;
ALTER TABLE locations DROP CONSTRAINT locations_address_check;
ALTER TABLE locations DROP CONSTRAINT locations_city_check;
ALTER TABLE locations DROP CONSTRAINT locations_state_check;
ALTER TABLE locations ADD CONSTRAINT locations_state_check CHECK (length(state) IN (0, 2));

-- Places OpenStreetMap returned, kept separately from deals. A place says where something is,
-- not that it honors any offer.
CREATE TABLE found_places (
    origin        TEXT NOT NULL CHECK (origin IN ('shop_scan', 'name_search')),
    name_key      TEXT NOT NULL CHECK (name_key <> ''),
    name          TEXT NOT NULL,
    lat           DOUBLE PRECISION NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon           DOUBLE PRECISION NOT NULL CHECK (lon BETWEEN -180 AND 180),
    address       TEXT NOT NULL DEFAULT '',
    phone         TEXT NOT NULL DEFAULT '',
    opening_hours TEXT NOT NULL DEFAULT '',
    website_url   TEXT NOT NULL DEFAULT '',
    retrieved_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (origin, name_key, lat, lon)
);
CREATE INDEX idx_found_places_name ON found_places (name_key);

-- Which names were searched for around a point, including those with no match.
CREATE TABLE place_searches (
    name_key    TEXT NOT NULL,
    lat         DOUBLE PRECISION NOT NULL,
    lon         DOUBLE PRECISION NOT NULL,
    searched_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (name_key, lat, lon)
);

-- +goose Down
-- Restoring the checks fails if a location without a full address exists, rather than deleting it.
DROP TABLE place_searches;
DROP TABLE found_places;
ALTER TABLE locations DROP CONSTRAINT locations_state_check;
ALTER TABLE locations ADD CONSTRAINT locations_state_check CHECK (length(trim(state)) = 2);
ALTER TABLE locations ADD CONSTRAINT locations_metro_check CHECK (length(trim(metro)) > 0);
ALTER TABLE locations ADD CONSTRAINT locations_address_check CHECK (length(trim(address)) > 0);
ALTER TABLE locations ADD CONSTRAINT locations_city_check CHECK (length(trim(city)) > 0);
