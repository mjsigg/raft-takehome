-- +goose Up

CREATE TABLE ai_judgments (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deal_listing_id     UUID NOT NULL REFERENCES deal_listings(id) ON DELETE CASCADE,
    model_tier          TEXT NOT NULL CHECK (model_tier IN ('jev', 'claude', 'deterministic')),
    model_name          TEXT NOT NULL CHECK (length(trim(model_name)) > 0),
    predicted_grade     TEXT NOT NULL CHECK (predicted_grade IN ('confirmed', 'likely', 'possible', 'unsure')),
    confidence          DOUBLE PRECISION NOT NULL CHECK (confidence BETWEEN 0 AND 1),
    is_legitimate_prob  DOUBLE PRECISION NOT NULL CHECK (is_legitimate_prob BETWEEN 0 AND 1),
    corroboration_score SMALLINT NOT NULL CHECK (corroboration_score BETWEEN 1 AND 5),
    rationale           TEXT NOT NULL DEFAULT '',
    raw_response        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE triage_decisions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deal_listing_id UUID NOT NULL REFERENCES deal_listings(id) ON DELETE CASCADE,
    action          TEXT NOT NULL CHECK (action IN ('approve', 'flag_conflict', 'edit', 'reject')),
    override_grade  TEXT CHECK (override_grade IS NULL OR override_grade IN ('confirmed', 'likely', 'possible', 'unsure')),
    note            TEXT NOT NULL DEFAULT '',
    reviewer        TEXT NOT NULL DEFAULT 'operator',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_ai_judgments_listing_created ON ai_judgments (deal_listing_id, created_at DESC);
CREATE INDEX idx_triage_decisions_listing_created ON triage_decisions (deal_listing_id, created_at DESC);

-- Projection view: latest live update, AI judgment, and human triage per deal listing & location.
CREATE VIEW v_live_navigator_feed AS
SELECT
    d.id AS listing_id,
    l.id AS location_id,
    b.id AS business_id,
    b.name AS business_name,
    b.scope,
    b.category,
    b.socials,
    l.metro,
    l.address,
    l.city,
    l.state,
    l.lat,
    l.lon,
    d.year,
    d.offer_summary,
    d.time_window,
    d.fulfillment,
    d.id_required,
    d.hours_note,
    d.status,
    COALESCE(ev.evidence_count, 0) AS evidence_count,
    lu.update_type AS latest_update_type,
    lu.wait_minutes AS latest_wait_minutes,
    lu.note AS latest_update_note,
    lu.created_at AS latest_update_at,
    aj.model_tier AS ai_model_tier,
    aj.predicted_grade AS ai_predicted_grade,
    aj.confidence AS ai_confidence,
    aj.rationale AS ai_rationale,
    td.action AS triage_action,
    td.override_grade AS triage_override_grade,
    td.note AS triage_note
FROM locations l
JOIN businesses b ON b.id = l.business_id
JOIN deal_listings d
  ON d.business_id = b.id
 AND (d.location_id IS NULL OR d.location_id = l.id)
LEFT JOIN (
    SELECT deal_listing_id, COUNT(*)::int AS evidence_count
    FROM source_evidence
    GROUP BY deal_listing_id
) ev ON ev.deal_listing_id = d.id
LEFT JOIN LATERAL (
    SELECT update_type, wait_minutes, note, created_at
    FROM live_updates
    WHERE location_id = l.id
    ORDER BY created_at DESC
    LIMIT 1
) lu ON true
LEFT JOIN LATERAL (
    SELECT model_tier, predicted_grade, confidence, rationale
    FROM ai_judgments
    WHERE deal_listing_id = d.id
    ORDER BY created_at DESC
    LIMIT 1
) aj ON true
LEFT JOIN LATERAL (
    SELECT action, override_grade, note
    FROM triage_decisions
    WHERE deal_listing_id = d.id
    ORDER BY created_at DESC
    LIMIT 1
) td ON true;

-- +goose Down

DROP VIEW IF EXISTS v_live_navigator_feed;
DROP TABLE IF EXISTS triage_decisions;
DROP TABLE IF EXISTS ai_judgments;
