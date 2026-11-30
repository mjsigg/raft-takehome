-- +goose Up
ALTER TABLE source_documents
    ADD COLUMN last_error TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE source_documents
    DROP COLUMN last_error;
