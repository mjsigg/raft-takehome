-- +goose Up
CREATE TABLE source_documents (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    canonical_url           TEXT NOT NULL UNIQUE,
    original_url            TEXT NOT NULL,
    submitted_urls          TEXT[] NOT NULL,
    publisher               TEXT NOT NULL,
    first_seen_at           TIMESTAMPTZ NOT NULL,
    last_checked_at         TIMESTAMPTZ NOT NULL,
    last_extracted_at       TIMESTAMPTZ,
    publisher_modified_at   TIMESTAMPTZ,
    extraction_method       TEXT NOT NULL,
    outcome                 TEXT NOT NULL CHECK (outcome IN (
        'fetch_failed', 'unsupported', 'extraction_unavailable', 'extraction_failed', 'no_candidates', 'candidates_produced'
    )),
    candidates              JSONB NOT NULL DEFAULT '[]'::jsonb
);

-- +goose Down
DROP TABLE source_documents;
