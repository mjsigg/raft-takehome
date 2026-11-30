-- +goose Up
ALTER TABLE deal_listings
    ADD COLUMN IF NOT EXISTS ai_verified BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS human_verified BOOLEAN NOT NULL DEFAULT false;

-- Existing active curated/seeded listings are marked human-verified.
UPDATE deal_listings
   SET human_verified = true
 WHERE status = 'active' AND human_verified = false;

-- +goose Down
ALTER TABLE deal_listings
    DROP COLUMN IF EXISTS human_verified,
    DROP COLUMN IF EXISTS ai_verified;
