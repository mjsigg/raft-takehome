-- +goose Up
-- The page blocks that the saved candidates cite.
ALTER TABLE source_documents
    ADD COLUMN blocks JSONB NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE source_documents
    DROP COLUMN blocks;
