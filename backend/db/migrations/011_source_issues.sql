-- +goose Up
ALTER TABLE source_documents
    ADD COLUMN issues JSONB NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE source_documents
    DROP COLUMN issues;
