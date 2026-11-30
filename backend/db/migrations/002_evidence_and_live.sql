-- +goose Up

CREATE TABLE source_evidence (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deal_listing_id UUID NOT NULL REFERENCES deal_listings(id) ON DELETE CASCADE,
    source_type     TEXT NOT NULL CHECK (source_type IN ('official_brand', 'local_news', 'military_list', 'social_reddit', 'atypical_tip')),
    source_name     TEXT NOT NULL CHECK (length(trim(source_name)) > 0),
    evidence_url    TEXT NOT NULL DEFAULT '',
    excerpt         TEXT NOT NULL CHECK (length(trim(excerpt)) > 0),
    raw_payload     JSONB NOT NULL DEFAULT '{}'::jsonb,
    observed_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    ingested_at     TIMESTAMPTZ NOT NULL DEFAULT now(),

    UNIQUE (deal_listing_id, source_type, source_name)
);

CREATE TABLE live_updates (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    location_id     UUID NOT NULL REFERENCES locations(id) ON DELETE CASCADE,
    deal_listing_id UUID REFERENCES deal_listings(id) ON DELETE SET NULL,
    update_type     TEXT NOT NULL CHECK (update_type IN ('open', 'wait_time', 'sold_out', 'deal_modified', 'new_discovery')),
    wait_minutes    INTEGER CHECK (wait_minutes IS NULL OR wait_minutes >= 0),
    note            TEXT NOT NULL CHECK (length(trim(note)) > 0),
    reported_by     TEXT NOT NULL DEFAULT 'seed_sim' CHECK (reported_by IN ('seed_sim', 'user', 'agent_intake')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_source_evidence_listing ON source_evidence (deal_listing_id);
CREATE INDEX idx_live_updates_location_created ON live_updates (location_id, created_at DESC);
CREATE INDEX idx_live_updates_created ON live_updates (created_at DESC);

-- +goose Down

DROP TABLE IF EXISTS live_updates;
DROP TABLE IF EXISTS source_evidence;
