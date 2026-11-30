-- +goose Up
-- A business may have several offers in a year. offer_key tells them apart; 'main' is a listing
-- that does not say which offer it is, such as seed data and everything saved before this.
ALTER TABLE deal_listings
    ADD COLUMN offer_key TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(offer_key)) > 0);
DROP INDEX uq_deal_listings_business_year;
DROP INDEX uq_deal_listings_location_year;
CREATE UNIQUE INDEX uq_deal_listings_business_year
    ON deal_listings (business_id, year, offer_key)
    WHERE location_id IS NULL;
CREATE UNIQUE INDEX uq_deal_listings_location_year
    ON deal_listings (business_id, location_id, year, offer_key)
    WHERE location_id IS NOT NULL;

-- +goose Down
-- Fails if a business already has several offers in a year, rather than deleting any.
DROP INDEX uq_deal_listings_business_year;
DROP INDEX uq_deal_listings_location_year;
CREATE UNIQUE INDEX uq_deal_listings_business_year
    ON deal_listings (business_id, year)
    WHERE location_id IS NULL;
CREATE UNIQUE INDEX uq_deal_listings_location_year
    ON deal_listings (business_id, location_id, year)
    WHERE location_id IS NOT NULL;
ALTER TABLE deal_listings
    DROP COLUMN offer_key;
