-- +goose Up
ALTER TABLE source_documents
    ADD COLUMN content_hash TEXT NOT NULL DEFAULT '',
    ADD COLUMN cleaned_text TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE source_documents
    DROP COLUMN cleaned_text,
    DROP COLUMN content_hash;
