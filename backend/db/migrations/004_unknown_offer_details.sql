-- +goose Up

ALTER TABLE deal_listings
    DROP CONSTRAINT deal_listings_time_window_check,
    ADD CONSTRAINT deal_listings_time_window_check
        CHECK (time_window IN ('morning', 'midday', 'evening', 'all_day', 'unknown')),
    DROP CONSTRAINT deal_listings_fulfillment_check,
    ADD CONSTRAINT deal_listings_fulfillment_check
        CHECK (fulfillment IN ('in_person', 'online', 'either', 'unknown'));

-- +goose Down

ALTER TABLE deal_listings
    DROP CONSTRAINT deal_listings_time_window_check,
    ADD CONSTRAINT deal_listings_time_window_check
        CHECK (time_window IN ('morning', 'midday', 'evening', 'all_day')),
    DROP CONSTRAINT deal_listings_fulfillment_check,
    ADD CONSTRAINT deal_listings_fulfillment_check
        CHECK (fulfillment IN ('in_person', 'online', 'either'));
