-- +goose Up

CREATE TABLE businesses (
    id          TEXT PRIMARY KEY CHECK (id ~ '^[a-z0-9]+(?:-[a-z0-9]+)*$'),
    name        TEXT NOT NULL CHECK (length(trim(name)) > 0),
    scope       TEXT NOT NULL CHECK (scope IN ('national_franchise', 'local')),
    category    TEXT NOT NULL CHECK (category IN ('food_drink', 'retail', 'service', 'attraction')),
    website_url TEXT NOT NULL DEFAULT '',
    socials     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE locations (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id TEXT NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    metro       TEXT NOT NULL CHECK (length(trim(metro)) > 0),
    address     TEXT NOT NULL CHECK (length(trim(address)) > 0),
    city        TEXT NOT NULL CHECK (length(trim(city)) > 0),
    state       TEXT NOT NULL CHECK (length(trim(state)) = 2),
    lat         DOUBLE PRECISION NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon         DOUBLE PRECISION NOT NULL CHECK (lon BETWEEN -180 AND 180),
    phone       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),

    UNIQUE (business_id, metro, address)
);

CREATE TABLE deal_listings (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id   TEXT NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    location_id   UUID REFERENCES locations(id) ON DELETE CASCADE,
    year          INTEGER NOT NULL CHECK (year BETWEEN 2015 AND 2100),
    offer_summary TEXT NOT NULL CHECK (length(trim(offer_summary)) > 0),
    time_window   TEXT NOT NULL CHECK (time_window IN ('morning', 'midday', 'evening', 'all_day')),
    fulfillment   TEXT NOT NULL CHECK (fulfillment IN ('in_person', 'online', 'either')),
    id_required   TEXT NOT NULL CHECK (id_required IN ('military_id', 'va_card', 'dd214', 'any_proof', 'none_stated')),
    hours_note    TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'unverified', 'conflicting', 'retracted')),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- At most one chain-wide deal per (business, year) when location_id is NULL.
CREATE UNIQUE INDEX uq_deal_listings_business_year
    ON deal_listings (business_id, year)
    WHERE location_id IS NULL;

-- At most one location-specific deal/override per (business, location, year).
CREATE UNIQUE INDEX uq_deal_listings_location_year
    ON deal_listings (business_id, location_id, year)
    WHERE location_id IS NOT NULL;

CREATE INDEX idx_locations_metro ON locations (metro);
CREATE INDEX idx_locations_business_id ON locations (business_id);
CREATE INDEX idx_deal_listings_business_year ON deal_listings (business_id, year DESC);
CREATE INDEX idx_deal_listings_year_status ON deal_listings (year, status);

-- +goose Down

DROP TABLE IF EXISTS deal_listings;
DROP TABLE IF EXISTS locations;
DROP TABLE IF EXISTS businesses;
