-- +goose Up
-- Who overrode a check, when, and why: {reason, username, at, problem}. On a deal, the offer was
-- doubted. On a source, the page check was overridden for the latest run.
ALTER TABLE deal_listings
    ADD COLUMN human_override JSONB;
ALTER TABLE source_documents
    ADD COLUMN human_override JSONB;

-- +goose Down
ALTER TABLE source_documents
    DROP COLUMN human_override;
ALTER TABLE deal_listings
    DROP COLUMN human_override;
