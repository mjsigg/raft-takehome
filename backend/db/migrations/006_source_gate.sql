-- +goose Up
ALTER TABLE source_documents
    DROP CONSTRAINT source_documents_outcome_check,
    ADD CONSTRAINT source_documents_outcome_check
        CHECK (outcome IN (
            'fetch_failed', 'unsupported', 'irrelevant',
            'extraction_unavailable', 'extraction_failed', 'no_candidates', 'candidates_produced'
        )),
    ADD COLUMN gate_provider TEXT NOT NULL DEFAULT '',
    ADD COLUMN gate_confidence DOUBLE PRECISION,
    ADD COLUMN gate_kind TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE source_documents
    DROP COLUMN gate_kind,
    DROP COLUMN gate_confidence,
    DROP COLUMN gate_provider,
    DROP CONSTRAINT source_documents_outcome_check,
    ADD CONSTRAINT source_documents_outcome_check
        CHECK (outcome IN (
            'fetch_failed', 'unsupported', 'extraction_unavailable', 'extraction_failed', 'no_candidates', 'candidates_produced'
        ));
