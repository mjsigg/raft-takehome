-- +goose Up
-- Runs are recorded before work begins so a crashed server leaves a visible trace,
-- and depth-1 child checks point back to the page whose link produced them.
ALTER TABLE source_documents
    DROP CONSTRAINT source_documents_outcome_check,
    ADD CONSTRAINT source_documents_outcome_check
        CHECK (outcome IN (
            'pending', 'fetch_failed', 'unsupported', 'irrelevant',
            'extraction_unavailable', 'extraction_failed', 'no_candidates', 'candidates_produced'
        )),
    ADD COLUMN run_state TEXT NOT NULL DEFAULT 'idle' CHECK (run_state IN ('idle', 'running', 'interrupted')),
    ADD COLUMN run_started_at TIMESTAMPTZ,
    ADD COLUMN parent_id UUID REFERENCES source_documents(id) ON DELETE SET NULL,
    ADD COLUMN depth SMALLINT NOT NULL DEFAULT 0,
    ADD COLUMN focus_merchant TEXT NOT NULL DEFAULT '';

CREATE INDEX source_documents_parent_idx ON source_documents (parent_id);

-- Candidates whose only missing field was a year later inferred from the document
-- were left 'incomplete' with nothing missing.
UPDATE source_documents d
   SET candidates = (
        SELECT jsonb_agg(
                 CASE WHEN c->>'state' = 'incomplete' AND jsonb_array_length(COALESCE(c->'missing_fields', '[]'::jsonb)) = 0
                      THEN jsonb_set(c, '{state}', '"complete"') ELSE c END
                 ORDER BY n)
          FROM jsonb_array_elements(d.candidates) WITH ORDINALITY AS t(c, n))
 WHERE jsonb_array_length(d.candidates) > 0;

-- +goose Down
DELETE FROM source_documents WHERE outcome = 'pending';
DROP INDEX source_documents_parent_idx;
ALTER TABLE source_documents
    DROP COLUMN focus_merchant,
    DROP COLUMN depth,
    DROP COLUMN parent_id,
    DROP COLUMN run_started_at,
    DROP COLUMN run_state,
    DROP CONSTRAINT source_documents_outcome_check,
    ADD CONSTRAINT source_documents_outcome_check
        CHECK (outcome IN (
            'fetch_failed', 'unsupported', 'irrelevant',
            'extraction_unavailable', 'extraction_failed', 'no_candidates', 'candidates_produced'
        ));
