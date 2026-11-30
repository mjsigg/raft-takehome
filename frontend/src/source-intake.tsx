import { createContext, useContext, useEffect, useState } from 'react';

const SOURCE_ENDPOINT = '/api/source-documents';

const OUTCOME_LABELS = {
  pending: 'Not finished',
  fetch_failed: 'Fetch failed',
  unsupported: 'Unsupported content type',
  irrelevant: 'Blocked by System 1 gate',
  extraction_unavailable: 'No Claude key configured',
  extraction_failed: 'Extraction failed',
  no_candidates: 'No offers found',
  candidates_produced: 'Draft offers extracted',
} as const;

type SourceOutcome = keyof typeof OUTCOME_LABELS;
type StageState = 'ok' | 'warn' | 'fail' | 'skip' | 'running' | 'review';
type StageKey = 'verify_url' | 'extract' | 'verify_content' | 'normalize' | 'promote';

type SourceCandidate = {
  state?: 'complete' | 'incomplete' | 'error';
  missing_fields?: string[];
  error?: string;
  warning?: string;
  overridable?: boolean;
  already_in_db?: boolean;
  db_match?: 'saved' | 'possible';
  listing: {
    observed_merchant: string;
    offer_summary: string;
    scope?: (typeof SCOPES)[number] | null;
    category?: (typeof CATEGORIES)[number] | null;
    stated_dates: string | null;
    year: number | null;
    eligibility: string[] | string | null;
    requires_id: boolean | null;
    id_proof: string | null;
    location_scope: string | null;
    status: string;
  };
  evidence: {
    source_type: string;
    source_name: string;
    evidence_url: string;
    excerpt: string;
  };
  detail_url?: string;
  citations?: { merchant_blocks: string[]; offer_blocks: string[]; detail_blocks: string[] | null };
};

type SourcePrompts = {
  gate_prompt: string;
  normalize_prompt: string;
  normalize_schema?: unknown;
};

const ISSUE_LEVELS = ['run', 'section', 'offer', 'field'] as const;

type SourceIssue = {
  level: (typeof ISSUE_LEVELS)[number];
  stage: string;
  code: string;
  merchant?: string;
  field?: string;
  detail: string;
};

type SourceDocument = {
  id: string;
  canonical_url: string;
  original_url: string;
  publisher: string;
  first_seen_at: string;
  last_checked_at: string;
  last_extracted_at: string | null;
  publisher_modified_at: string | null;
  extraction_method: 'claude' | '';
  gate_provider?: string;
  gate_confidence?: number | null;
  gate_kind?: string;
  human_override?: { reason: string; username: string; at: string; problem: string };
  coverage?: { blocks: number; cited: number; uncited: Array<{ id: string; kind: string; text: string }> };
  content_hash?: string;
  content_bytes?: number;
  text_preview?: string;
  last_error?: string;
  outcome: SourceOutcome;
  candidates: SourceCandidate[];
  issues: SourceIssue[];
  run_state?: 'idle' | 'running' | 'interrupted';
  run_started_at?: string | null;
  parent_id?: string;
  depth?: number;
  focus_merchant?: string;
  normalize_prompt?: string;
  links?: { total: number; followed: number; failed: number };
};

type IntakeSettings = {
  gate_provider: string;
  default_model: string;
  available_models: string[];
  timezone: string;
  stream_silence_seconds: number;
  child_links_per_run: number;
  username: string;
};

// The server's username, recorded on overrides.
const UsernameContext = createContext('');

type SourceList = {
  enabled: boolean;
  timezone?: string;
  settings: IntakeSettings;
  prompts?: SourcePrompts;
  documents: SourceDocument[];
};

type LiveStage = {
  key: StageKey;
  title: string;
  summary: string;
  state: StageState;
  startedAt?: number;
  elapsedMs?: number;
};

type StageEvent = {
  stage: StageKey | 'done' | 'error' | 'links';
  state: StageState;
  summary: string;
  source?: string;
  depth?: number;
  url?: string;
  parent_id?: string;
  elapsed_ms?: number;
  document?: SourceDocument;
};

type IntakeRun =
  | {
      key: string;
      status: 'running';
      submittedURL: string;
      stages: LiveStage[];
      activeStage: StageKey;
      partialDoc?: SourceDocument;
      parentID?: string;
    }
  | { key: string; status: 'error'; submittedURL: string; message: string; parentID?: string }
  | { key: string; status: 'done'; doc: SourceDocument; timings?: Partial<Record<StageKey, number>> };

function initialLiveStages(): LiveStage[] {
  return [
    { key: 'verify_url', title: 'VerifyURL', summary: 'queued', state: 'skip' },
    { key: 'extract', title: 'Extract', summary: 'queued', state: 'skip' },
    { key: 'verify_content', title: 'VerifyContent', summary: 'queued', state: 'skip' },
    { key: 'normalize', title: 'Normalize', summary: 'queued', state: 'skip' },
    { key: 'promote', title: 'CompareAndPromote', summary: 'queued', state: 'skip' },
  ];
}

const EXAMPLE_SOURCES = [
  { label: 'VA News 2026', url: 'https://news.va.gov/150505/2026-veterans-day-discounts-free-meals-offers/' },
  { label: 'VA Year-Round', url: 'https://news.va.gov/85765/veteran-discounts-available-year-round/' },
  { label: 'Yahoo Deals', url: 'https://www.yahoo.com/lifestyle/articles/best-veterans-day-deals-honor-171817800.html' },
  { label: 'Dinova Guide', url: 'https://www.dinova.com/dining-guide/veterans-day-guide/' },
  { label: 'Focus Daily (2021)', url: 'https://www.focusdailynews.com/2021-veterans-day-freebies-discounts/' },
  { label: 'YouTube 2026', url: 'https://www.youtube.com/watch?v=uvy7UWIGuso' },
  { label: 'Military.com', url: 'https://www.military.com/veterans-day/restaurants-veterans-day-military-discounts.html' },
  { label: 'The Alamo', url: 'https://www.thealamo.org/veterans-day' },
  { label: 'example.com', url: 'https://example.com/' },
] as const;

const SCOPES = ['local', 'national_franchise'] as const;
const CATEGORIES = ['food_drink', 'retail', 'service', 'attraction'] as const;
const ID_PROOFS = ['none_stated', 'any_proof', 'military_id', 'va_card', 'dd214'] as const;

type ParseResult<T> = { ok: true; value: T } | { ok: false; error: string };

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function parseSourceDocument(raw: unknown): ParseResult<SourceDocument> {
  if (!isRecord(raw)) return { ok: false, error: 'SourceDocument must be an object' };
  if (typeof raw.id !== 'string' || typeof raw.canonical_url !== 'string' || typeof raw.publisher !== 'string') {
    return { ok: false, error: 'SourceDocument missing required identity fields (id, canonical_url, publisher)' };
  }
  if (typeof raw.outcome !== 'string' || !(raw.outcome in OUTCOME_LABELS)) {
    return { ok: false, error: `SourceDocument has unknown outcome: ${String(raw.outcome)}` };
  }
  if (!Array.isArray(raw.candidates)) {
    return { ok: false, error: 'SourceDocument.candidates must be an array' };
  }
  if (!Array.isArray(raw.issues)) {
    return { ok: false, error: 'SourceDocument.issues must be an array' };
  }
  return { ok: true, value: raw as unknown as SourceDocument };
}

function parseSourceList(raw: unknown): ParseResult<SourceList> {
  if (!isRecord(raw) || typeof raw.enabled !== 'boolean' || !Array.isArray(raw.documents)) {
    return { ok: false, error: 'SourceDocumentsResponse invalid shape' };
  }
  if (!isRecord(raw.settings) || typeof raw.settings.stream_silence_seconds !== 'number' || typeof raw.settings.child_links_per_run !== 'number') {
    return { ok: false, error: 'SourceDocumentsResponse missing intake settings' };
  }
  const docs: SourceDocument[] = [];
  for (const item of raw.documents) {
    const parsed = parseSourceDocument(item);
    if (!parsed.ok) return parsed;
    docs.push(parsed.value);
  }
  return {
    ok: true,
    value: {
      enabled: raw.enabled,
      timezone: typeof raw.timezone === 'string' ? raw.timezone : undefined,
      settings: raw.settings as unknown as IntakeSettings,
      prompts: isRecord(raw.prompts) ? (raw.prompts as unknown as SourcePrompts) : undefined,
      documents: docs,
    },
  };
}

function parseStageEvent(raw: unknown): ParseResult<StageEvent> {
  if (!isRecord(raw) || typeof raw.stage !== 'string' || typeof raw.state !== 'string' || typeof raw.summary !== 'string') {
    return { ok: false, error: 'StageEvent missing required fields (stage, state, summary)' };
  }
  let document: SourceDocument | undefined;
  if (raw.document !== undefined && raw.document !== null) {
    const parsedDoc = parseSourceDocument(raw.document);
    if (!parsedDoc.ok) return parsedDoc;
    document = parsedDoc.value;
  }
  return {
    ok: true,
    value: {
      stage: raw.stage as StageEvent['stage'],
      state: raw.state as StageState,
      summary: raw.summary,
      source: typeof raw.source === 'string' ? raw.source : undefined,
      depth: typeof raw.depth === 'number' ? raw.depth : undefined,
      url: typeof raw.url === 'string' ? raw.url : undefined,
      parent_id: typeof raw.parent_id === 'string' ? raw.parent_id : undefined,
      elapsed_ms: typeof raw.elapsed_ms === 'number' ? raw.elapsed_ms : undefined,
      document,
    },
  };
}

function formatTime(iso: string | null, timeZone: string): string {
  if (!iso || iso.startsWith('0001-')) return '—';
  return new Intl.DateTimeFormat(undefined, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
    timeZone,
    timeZoneName: 'short',
  }).format(new Date(iso));
}

function formatBytes(bytes?: number): string {
  if (!bytes) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  return `${(bytes / 1024).toFixed(1)} KB`;
}

function statusMark(state: StageState): string {
  switch (state) {
    case 'ok':
      return '✓';
    case 'warn':
      return '!';
    case 'fail':
      return '✕';
    case 'skip':
      return '—';
    case 'running':
      return '…';
    case 'review':
      return '→';
  }
}

function StageStatusMark({ state }: { state: StageState }) {
  if (state === 'running') {
    return <span className="tui-spinner" aria-label="running" />;
  }
  return <span className={`tui-mark tui-mark-${state}`} aria-label={state}>{statusMark(state)}</span>;
}

function formatDuration(ms?: number): string {
  if (ms === undefined || ms === null) return '';
  if (ms < 1000) return `${ms}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

type OfferTally = { found: number; saved: number; possible: number; ready: number; review: number };

// A doubted offer stays in review even when its business is already saved.
function offerGroup(c: SourceCandidate): Exclude<keyof OfferTally, 'found'> {
  if (c.db_match === 'saved') return 'saved';
  if (c.state === 'error') return 'review';
  return c.db_match === 'possible' ? 'possible' : 'ready';
}

function isMatched(c: SourceCandidate): boolean {
  return offerGroup(c) === 'saved' || offerGroup(c) === 'possible';
}

// Every offer is in exactly one group, so the groups add up to found.
function tallyOffers(doc: SourceDocument): OfferTally {
  const tally = { found: doc.candidates.length, saved: 0, possible: 0, ready: 0, review: 0 };
  for (const c of doc.candidates) {
    tally[offerGroup(c)]++;
  }
  return tally;
}

function tallyText(t: OfferTally): string {
  const parts = [
    t.saved > 0 ? `${t.saved} saved` : '',
    t.possible > 0 ? `${t.possible} possible match` : '',
    t.ready > 0 ? `${t.ready} ready` : '',
    t.review > 0 ? `${t.review} review` : '',
  ].filter(Boolean);
  return `${t.found} found = ${parts.join(' + ')}`;
}

function deriveStages(doc: SourceDocument, timings?: Partial<Record<StageKey, number>>): Array<{ key: StageKey; title: string; summary: string; elapsed: string; state: StageState }> {
  if (doc.outcome === 'pending') {
    const running = doc.run_state === 'running';
    const rows: Array<[StageKey, string]> = [
      ['verify_url', 'VerifyURL'], ['extract', 'Extract'], ['verify_content', 'VerifyContent'],
      ['normalize', 'Normalize'], ['promote', 'CompareAndPromote'],
    ];
    return rows.map(([key, title]) => key === 'verify_url'
      ? { key, title, summary: running ? 'running on server' : 'interrupted before finishing', elapsed: '', state: running ? 'running' : 'fail' }
      : { key, title, summary: 'not reached', elapsed: '', state: 'skip' });
  }
  const urlState: StageState =
    doc.outcome === 'fetch_failed' ? 'fail' : doc.outcome === 'unsupported' ? 'warn' : 'ok';
  const urlSummary =
    doc.outcome === 'fetch_failed' ? 'fetch failed' : doc.outcome === 'unsupported' ? 'unsupported type' : `200 OK · ${doc.publisher}`;

  const extractState: StageState =
    doc.outcome === 'fetch_failed' || doc.outcome === 'unsupported'
      ? 'skip'
      : doc.content_bytes || doc.content_hash
        ? 'ok'
        : 'warn';
  const extractSummary =
    extractState === 'skip'
      ? 'skipped'
      : extractState === 'warn'
        ? 'not cached'
        : `${formatBytes(doc.content_bytes)}${doc.content_hash ? ` · ${doc.content_hash.slice(0, 8)}` : ''}`;

  let contentState: StageState = 'skip';
  let contentSummary = 'skipped';
  if (doc.outcome !== 'fetch_failed' && doc.outcome !== 'unsupported' && doc.gate_provider) {
    const pct = doc.gate_confidence != null ? `${Math.round(doc.gate_confidence * 100)}%` : '—';
    contentState = doc.outcome === 'irrelevant' ? 'fail' : 'ok';
    contentSummary = `${doc.gate_provider} · ${doc.gate_kind || 'unknown'} · ${pct}`;
  }

  const reviewCount = doc.candidates.filter(c => c.state === 'error').length;
  const readyCount = doc.candidates.length - reviewCount;
  const unreadableCount = doc.issues.filter(i => i.code === 'offer_malformed').length;
  const sectionCount = doc.issues.filter(i => i.level === 'section').length;
  let normState: StageState = 'skip';
  let normSummary = 'skipped';
  switch (doc.outcome) {
    case 'extraction_unavailable':
      normState = 'warn';
      normSummary = 'Claude key unset';
      break;
    case 'extraction_failed':
      normState = 'fail';
      normSummary = 'extraction error';
      break;
    case 'no_candidates':
      normState = 'warn';
      normSummary = '0 candidates';
      break;
    case 'candidates_produced':
      normState = reviewCount > 0 || unreadableCount > 0 || sectionCount > 0 ? 'warn' : 'ok';
      normSummary = [
        `${readyCount} passed`,
        reviewCount > 0 ? `${reviewCount} need review` : '',
        unreadableCount > 0 ? `${unreadableCount} unreadable` : '',
        sectionCount > 0 ? `${sectionCount} section problem(s)` : '',
      ].filter(Boolean).join(' · ');
      break;
  }

  // Done only when every offer found is saved.
  const tally = tallyOffers(doc);
  const promoteState: StageState = tally.found === 0 ? 'skip' : tally.saved === tally.found ? 'ok' : 'review';
  const promoteSummary = doc.candidates.length > 0
    ? tallyText(tally)
    : 'no candidates';

  return [
    { key: 'verify_url', title: 'VerifyURL', summary: urlSummary, elapsed: formatDuration(timings?.verify_url), state: urlState },
    { key: 'extract', title: 'Extract', summary: extractSummary, elapsed: formatDuration(timings?.extract), state: extractState },
    { key: 'verify_content', title: 'VerifyContent', summary: contentSummary, elapsed: formatDuration(timings?.verify_content), state: contentState },
    { key: 'normalize', title: 'Normalize', summary: normSummary, elapsed: formatDuration(timings?.normalize), state: normState },
    { key: 'promote', title: 'CompareAndPromote', summary: promoteSummary, elapsed: '', state: promoteState },
  ];
}

function FieldVal({ value }: { value: string | number | null | undefined }) {
  if (value === null || value === undefined || value === '') {
    return <span className="tui-unknown">unknown</span>;
  }
  return <span>{String(value)}</span>;
}

function InlineEditField({
  label,
  value,
  placeholder = 'click to edit',
  disabled,
  onCommit,
}: {
  label: string;
  value: string;
  placeholder?: string;
  disabled?: boolean;
  onCommit: (next: string) => void;
}) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(value);

  useEffect(() => {
    setDraft(value);
  }, [value]);

  if (editing && !disabled) {
    return (
      <input
        aria-label={label}
        className="tui-inline-input"
        autoFocus
        value={draft}
        onChange={e => setDraft(e.target.value)}
        onBlur={() => {
          setEditing(false);
          onCommit(draft.trim());
        }}
        onKeyDown={e => {
          if (e.key === 'Enter') {
            e.preventDefault();
            setEditing(false);
            onCommit(draft.trim());
          } else if (e.key === 'Escape') {
            setDraft(value);
            setEditing(false);
          }
        }}
      />
    );
  }

  return (
    <button
      type="button"
      className="tui-editable-val"
      disabled={disabled}
      title="Click to edit"
      onClick={() => {
        setDraft(value);
        setEditing(true);
      }}
    >
      {value ? <span>{value}</span> : <span className="tui-unknown">{placeholder}</span>}
    </button>
  );
}

function inferDefaultIDProof(requiresID: boolean | null, rawProof: string | null): (typeof ID_PROOFS)[number] {
  const p = (rawProof ?? '').toLowerCase();
  if (p.includes('dd-214') || p.includes('dd214')) return 'dd214';
  if (p.includes('military id')) return 'military_id';
  if (p.includes('va ')) return 'va_card';
  if (p.trim() !== '' || requiresID) return 'any_proof';
  return 'none_stated';
}

function CompareCandidateCard({
  docID,
  index,
  candidate,
  busy,
  defaultScope,
  selected,
  externalPromoted,
  onToggleSelect,
  onPromoted,
  onDeepCheck,
}: {
  docID: string;
  index: number;
  candidate: SourceCandidate;
  busy: boolean;
  defaultScope: (typeof SCOPES)[number];
  selected: boolean;
  externalPromoted: boolean;
  onToggleSelect: () => void;
  onPromoted: () => void;
  onDeepCheck: (detailURL: string, merchant: string) => void;
}) {
  const [businessName, setBusinessName] = useState(candidate.listing.observed_merchant);
  const [offerSummary, setOfferSummary] = useState(candidate.listing.offer_summary);
  const [hoursNote, setHoursNote] = useState(candidate.listing.stated_dates ?? '');
  const [idRequired, setIDRequired] = useState<(typeof ID_PROOFS)[number]>(
    inferDefaultIDProof(candidate.listing.requires_id, candidate.listing.id_proof),
  );
  const [scope, setScope] = useState<(typeof SCOPES)[number]>(candidate.listing.scope ?? defaultScope);
  const [category, setCategory] = useState<(typeof CATEGORIES)[number]>(candidate.listing.category ?? 'food_drink');
  const [year, setYear] = useState<number>(candidate.listing.year ?? 2026);
  const [status, setStatus] = useState<'idle' | 'saving' | 'saved' | 'dismissed' | 'error'>('idle');
  const [errorMsg, setErrorMsg] = useState('');
  const [overrideReason, setOverrideReason] = useState('');
  const username = useContext(UsernameContext);
  const [childBusy, setChildBusy] = useState(false);
  const [childError, setChildError] = useState('');
  const [childDoc, setChildDoc] = useState<SourceDocument | null>(null);

  async function runInlineChildCheck() {
    if (!candidate.detail_url || childBusy) return;
    setChildBusy(true);
    setChildError('');
    try {
      const res = await fetch(SOURCE_ENDPOINT, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          url: candidate.detail_url,
          focus_merchant: businessName,
          depth: 1,
          parent_id: docID,
        }),
      });
      if (!res.ok) {
        const problem: { error?: string } = await res.json().catch(() => ({}));
        setChildError(problem.error || `Child check failed (HTTP ${res.status})`);
        return;
      }
      const parsed = parseSourceDocument(await res.json());
      if (!parsed.ok) {
        setChildError(parsed.error);
        return;
      }
      setChildDoc(parsed.value);
      // Auto-fill any blank parent fields from the first valid child candidate.
      const best = parsed.value.candidates.find(c => c.state !== 'error') ?? parsed.value.candidates[0];
      if (best) {
        if (!hoursNote && best.listing.stated_dates) setHoursNote(best.listing.stated_dates);
        if (idRequired === 'none_stated') {
          const inferred = inferDefaultIDProof(best.listing.requires_id, best.listing.id_proof);
          if (inferred !== 'none_stated') setIDRequired(inferred);
        }
        if (best.listing.year) setYear(best.listing.year);
        if (best.listing.scope) setScope(best.listing.scope);
        if (best.listing.category) setCategory(best.listing.category);
      }
    } catch {
      setChildError('Network error running child page check.');
    } finally {
      setChildBusy(false);
    }
  }

  useEffect(() => {
    if (externalPromoted && status !== 'saved') {
      setStatus('saved');
    }
  }, [externalPromoted, status]);

  const isEdited =
    businessName !== candidate.listing.observed_merchant ||
    offerSummary !== candidate.listing.offer_summary ||
    hoursNote !== (candidate.listing.stated_dates ?? '');

  if (status === 'dismissed') {
    return (
      <div className="tui-candidate tui-candidate-dismissed">
        <span className="tui-dim">Dismissed: {businessName}</span>
        <button type="button" className="tui-link-btn" onClick={() => setStatus('idle')}>Undo</button>
      </div>
    );
  }

  async function promote() {
    setStatus('saving');
    setErrorMsg('');
    try {
      const response = await fetch(`${SOURCE_ENDPOINT}/${encodeURIComponent(docID)}/promote`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          candidate_index: index,
          business_name: businessName,
          offer_summary: offerSummary,
          hours_note: hoursNote,
          id_required: idRequired,
          scope,
          category,
          year,
          status: 'active',
          ...(needsOverride ? { override_reason: overrideReason.trim() } : {}),
        }),
      });
      if (!response.ok) {
        const problem: { error?: string } = await response.json().catch(() => ({}));
        setStatus('error');
        setErrorMsg(problem.error || 'Could not promote candidate.');
        return;
      }
      setStatus('saved');
      onPromoted();
    } catch {
      setStatus('error');
      setErrorMsg('Network error promoting candidate.');
    }
  }

  const locked = status === 'saving' || status === 'saved';

  const isErrorCard = candidate.state === 'error';
  const blocked = isErrorCard && !candidate.overridable;
  // Vouching for an offer takes a reason; the server records the username and date.
  const needsOverride =
    isErrorCard ||
    businessName !== candidate.listing.observed_merchant ||
    offerSummary !== candidate.listing.offer_summary;
  const overrideMissing = needsOverride && overrideReason.trim() === '';

  return (
    <div className={`tui-candidate${isErrorCard ? ' tui-candidate--error' : ''}`}>
      {isErrorCard && (
        <div className="tui-card-err-banner">
          <span className="tui-mark tui-mark-fail">✕</span>
          <span>Needs review: {candidate.error || 'failed validation'} — {blocked ? 'its evidence is not on the page, so it cannot be overridden' : 'a person can vouch for it with a reason'}</span>
        </div>
      )}
      {!isErrorCard && candidate.warning && <p className="tui-warn-line">! {candidate.warning}</p>}
      <div className="tui-candidate-head">
        <div className="tui-candidate-title">
          <input
            type="checkbox"
            aria-label={`Select ${businessName}`}
            checked={selected}
            disabled={locked}
            onChange={onToggleSelect}
            className="tui-select-box"
          />
          <InlineEditField
            label="Business name"
            value={businessName}
            disabled={locked}
            onCommit={next => { if (next) setBusinessName(next); }}
          />
        </div>
        <span className="tui-dim">
          {isEdited ? 'edited · ' : ''}
          {candidate.state === 'incomplete' && candidate.missing_fields?.length
            ? `incomplete (missing: ${candidate.missing_fields.join(', ')}) · `
            : candidate.state === 'complete'
              ? 'complete · '
              : ''}
          #{index + 1}
        </span>
      </div>

      <div className="tui-compare-grid">
        <div className="tui-compare-col">
          <div className="tui-col-label">
            Source excerpt ·{' '}
            <a href={candidate.evidence.evidence_url} target="_blank" rel="noopener noreferrer" className="tui-inline-link">
              open page ↗
            </a>
          </div>
          <blockquote className="tui-excerpt">&ldquo;{candidate.evidence.excerpt}&rdquo;</blockquote>
        </div>
        <div className="tui-compare-col">
          <div className="tui-col-label">Extracted contract (click any value to edit)</div>
          <dl className="tui-kv">
            <dt>offer</dt>
            <dd>
              <InlineEditField
                label="Offer summary"
                value={offerSummary}
                disabled={locked}
                onCommit={next => { if (next) setOfferSummary(next); }}
              />
            </dd>
            <dt>dates/hours</dt>
            <dd>
              <InlineEditField
                label="Dates or hours note"
                value={hoursNote}
                placeholder="unknown (click to add)"
                disabled={locked}
                onCommit={setHoursNote}
              />
            </dd>
            <dt>eligibility</dt>
            <dd>
              {(() => {
                const raw = candidate.listing.eligibility;
                const tags = Array.isArray(raw) ? raw : typeof raw === 'string' && raw.trim() ? [raw.trim()] : [];
                if (tags.length === 0) return <span className="tui-unknown">unknown</span>;
                return (
                  <span className="tui-tag-list">
                    {tags.map(tag => (
                      <span key={tag} className="tui-tag">{tag}</span>
                    ))}
                  </span>
                );
              })()}
            </dd>
            <dt>scope_text</dt><dd><FieldVal value={candidate.listing.location_scope} /></dd>
          </dl>
        </div>
      </div>

      <div className="tui-promote-bar">
        <div className="tui-promote-fields">
          <label className="tui-promote-field">
            <span className="tui-col-label">Scope</span>
            <select value={scope} disabled={locked} onChange={e => setScope(e.target.value as (typeof SCOPES)[number])}>
              {SCOPES.map(s => <option key={s} value={s}>{s}</option>)}
            </select>
          </label>
          <label className="tui-promote-field">
            <span className="tui-col-label">Category</span>
            <select value={category} disabled={locked} onChange={e => setCategory(e.target.value as (typeof CATEGORIES)[number])}>
              {CATEGORIES.map(c => <option key={c} value={c}>{c}</option>)}
            </select>
          </label>
          <label className="tui-promote-field">
            <span className="tui-col-label">ID Proof</span>
            <select value={idRequired} disabled={locked} onChange={e => setIDRequired(e.target.value as (typeof ID_PROOFS)[number])}>
              {ID_PROOFS.map(p => <option key={p} value={p}>{p}</option>)}
            </select>
          </label>
          <label className="tui-promote-field">
            <span className="tui-col-label">Year</span>
            <select value={year} disabled={locked} onChange={e => setYear(Number(e.target.value))}>
              {[2020, 2021, 2022, 2023, 2024, 2025, 2026, 2027].map(y => <option key={y} value={y}>{y}</option>)}
            </select>
          </label>
        </div>
        <div className="tui-promote-actions">
          {candidate.detail_url && (
            <button
              type="button"
              className="tui-chip"
              disabled={busy || childBusy}
              title={candidate.detail_url}
              onClick={() => void runInlineChildCheck()}
            >
              {childBusy ? 'Checking child…' : childDoc ? 'Re-check child ↻' : 'Deep-check child →'}
            </button>
          )}
          {status !== 'saved' && (
            <button type="button" className="tui-dismiss-btn" disabled={locked} onClick={() => setStatus('dismissed')}>Dismiss</button>
          )}
          {needsOverride && !blocked && status !== 'saved' && (
            <>
            <input
              className="tui-override-input"
              aria-label="Why this offer is right"
              placeholder="why is this right? (required)"
              maxLength={500}
              value={overrideReason}
              disabled={locked}
              onChange={e => setOverrideReason(e.target.value)}
            />
            <span className="tui-dim">Overriding as {username}</span>
            </>
          )}
          <button
            type="button"
            className="tui-promote-btn"
            disabled={locked || blocked || overrideMissing}
            onClick={() => void promote()}
          >
            {status === 'saved' ? 'Promoted ✓' : status === 'saving' ? 'Promoting…' : needsOverride ? 'Override & Promote' : 'Verify & Promote'}
          </button>
        </div>
      </div>
      {status === 'error' && <p className="tui-err-line">{errorMsg}</p>}
      {childError && <p className="tui-err-line">Child check: {childError}</p>}
      {childDoc && (() => {
        const bestChild = childDoc.candidates.find(c => c.state !== 'error') ?? childDoc.candidates[0];
        return (
          <details className="tui-child-review" open>
            <summary className="tui-run-summary">
              <span className="tui-arrow" aria-hidden="true" />
              <strong className="tui-verb">Child verification · {childDoc.publisher}</strong>
              <span className="tui-stage-summary">
                {bestChild
                  ? `${childDoc.candidates.length} offer(s) · ${childDoc.gate_provider || 'checked'}`
                  : `${OUTCOME_LABELS[childDoc.outcome]}${childDoc.last_error ? ` · ${childDoc.last_error}` : ''}`}
              </span>
              <span className={`tui-mark tui-mark-${bestChild ? 'ok' : 'warn'}`}>{bestChild ? '✓' : '!'}</span>
            </summary>
            <div className="tui-child-body">
              <div className="tui-col-label">
                Child page ·{' '}
                <a href={childDoc.canonical_url} target="_blank" rel="noopener noreferrer" className="tui-inline-link">
                  {childDoc.canonical_url} ↗
                </a>
                {' · '}
                <button
                  type="button"
                  className="tui-link-btn"
                  onClick={() => onDeepCheck(childDoc.canonical_url, businessName)}
                >
                  Open full run
                </button>
              </div>
              {bestChild ? (
                <>
                  <blockquote className="tui-excerpt">&ldquo;{bestChild.evidence.excerpt}&rdquo;</blockquote>
                  <dl className="tui-kv">
                    <dt>child offer</dt><dd>{bestChild.listing.offer_summary}</dd>
                    <dt>child dates</dt><dd>{bestChild.listing.stated_dates || 'not stated'}</dd>
                    <dt>child proof</dt><dd>{bestChild.listing.id_proof || 'not stated'}</dd>
                  </dl>
                  <button
                    type="button"
                    className="tui-bar-btn"
                    disabled={locked}
                    onClick={() => {
                      if (bestChild.listing.offer_summary) setOfferSummary(bestChild.listing.offer_summary);
                      if (bestChild.listing.stated_dates) setHoursNote(bestChild.listing.stated_dates);
                      if (bestChild.listing.year) setYear(bestChild.listing.year);
                      if (bestChild.listing.scope) setScope(bestChild.listing.scope);
                      if (bestChild.listing.category) setCategory(bestChild.listing.category);
                      setIDRequired(inferDefaultIDProof(bestChild.listing.requires_id, bestChild.listing.id_proof));
                    }}
                  >
                    Use child offer &amp; fields ↑
                  </button>
                </>
              ) : (
                <p className="tui-dim">
                  No additional offer extracted from child page ({OUTCOME_LABELS[childDoc.outcome]}
                  {childDoc.last_error ? `: ${childDoc.last_error}` : ''}).
                </p>
              )}
            </div>
          </details>
        );
      })()}
    </div>
  );
}

function PromoteCandidateList({
  doc,
  busy,
  onDeepCheck,
  onChanged,
}: {
  doc: SourceDocument;
  busy: boolean;
  onChanged: (docID: string) => void;
  onDeepCheck: (detailURL: string, merchant: string) => void;
}) {
  const defaultScope: (typeof SCOPES)[number] = doc.gate_kind === 'roundup' ? 'national_franchise' : 'local';
  const [filter, setFilter] = useState<'pending' | 'ready' | 'review' | 'in_db'>('pending');
  const [promoted, setPromoted] = useState<Set<number>>(() => new Set(
    doc.candidates.map((c, idx) => (isMatched(c) ? idx : -1)).filter(idx => idx >= 0),
  ));

  const inDBIndices = doc.candidates
    .map((_, idx) => (promoted.has(idx) ? idx : -1))
    .filter(idx => idx >= 0);
  const readyNewIndices = doc.candidates
    .map((c, idx) => (!promoted.has(idx) && c.state !== 'error' ? idx : -1))
    .filter(idx => idx >= 0);
  const reviewNewIndices = doc.candidates
    .map((c, idx) => (!promoted.has(idx) && c.state === 'error' ? idx : -1))
    .filter(idx => idx >= 0);

  const [selected, setSelected] = useState<Set<number>>(() => new Set(readyNewIndices));
  const [bulkBusy, setBulkBusy] = useState(false);
  const [bulkProgress, setBulkProgress] = useState('');
  const [bulkError, setBulkError] = useState('');
  const [addedOffers, setAddedOffers] = useState<Set<number>>(new Set());

  useEffect(() => {
    const existing = new Set(
      doc.candidates.map((c, idx) => (isMatched(c) ? idx : -1)).filter(idx => idx >= 0),
    );
    const freshReady = doc.candidates
      .map((c, idx) => (!existing.has(idx) && c.state !== 'error' ? idx : -1))
      .filter(idx => idx >= 0);
    setFilter('pending');
    setPromoted(existing);
    setAddedOffers(new Set());
    setSelected(new Set(freshReady));
    setBulkProgress('');
    setBulkError('');
  }, [doc.id, doc.candidates.length]);

  const unpromotedSelected = readyNewIndices.filter(idx => selected.has(idx));
  const allSelected = readyNewIndices.length > 0 && readyNewIndices.every(idx => selected.has(idx));

  function toggleAll() {
    if (allSelected) {
      setSelected(new Set());
    } else {
      setSelected(new Set(readyNewIndices));
    }
  }

  function toggleOne(idx: number) {
    setSelected(prev => {
      const next = new Set(prev);
      if (next.has(idx)) next.delete(idx);
      else next.add(idx);
      return next;
    });
  }

  // This business already has an offer. Only a person can say this one is different.
  async function addAnotherOffer(idx: number) {
    const listing = doc.candidates[idx].listing;
    setBulkError('');
    try {
      const res = await fetch(`${SOURCE_ENDPOINT}/${encodeURIComponent(doc.id)}/promote`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          candidate_index: idx,
          id_required: inferDefaultIDProof(listing.requires_id, listing.id_proof),
          scope: listing.scope ?? defaultScope,
          category: listing.category ?? 'food_drink',
          year: listing.year ?? 2026,
          status: 'active',
          another_offer: true,
        }),
      });
      if (res.ok) {
        setAddedOffers(prev => new Set(prev).add(idx));
        onChanged(doc.id);
        return;
      }
      const problem: { error?: string } = await res.json().catch(() => ({}));
      setBulkError(problem.error || 'Could not add the offer.');
    } catch {
      setBulkError('Network error adding the offer.');
    }
  }

  async function promoteAllSelected() {
    if (bulkBusy || unpromotedSelected.length === 0) return;
    setBulkBusy(true);
    setBulkError('');
    let done = 0;
    let failed = 0;

    for (const idx of unpromotedSelected) {
      const candidate = doc.candidates[idx];
      if (!candidate) continue;
      setBulkProgress(`Promoting ${done + 1}/${unpromotedSelected.length}…`);
      try {
        const res = await fetch(`${SOURCE_ENDPOINT}/${encodeURIComponent(doc.id)}/promote`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            candidate_index: idx,
            business_name: candidate.listing.observed_merchant,
            offer_summary: candidate.listing.offer_summary,
            hours_note: candidate.listing.stated_dates ?? '',
            id_required: inferDefaultIDProof(candidate.listing.requires_id, candidate.listing.id_proof),
            scope: candidate.listing.scope ?? defaultScope,
            category: candidate.listing.category ?? 'food_drink',
            year: candidate.listing.year ?? 2026,
            status: 'active',
          }),
        });
        if (res.ok) {
          done++;
          setPromoted(prev => new Set(prev).add(idx));
        } else {
          failed++;
        }
      } catch {
        failed++;
      }
    }

    if (done > 0) onChanged(doc.id);
    setBulkBusy(false);
    setBulkProgress(done > 0 ? `Promoted ${done} deal${done === 1 ? '' : 's'} ✓` : '');
    if (failed > 0) {
      setBulkError(`${failed} candidate${failed === 1 ? '' : 's'} failed to promote.`);
    }
  }

  if (doc.candidates.length === 0) {
    return <p className="tui-dim">No candidates ready to promote for this source yet.</p>;
  }

  const pendingCount = readyNewIndices.length + reviewNewIndices.length;
  const visibleReady = filter === 'pending' || filter === 'ready' ? readyNewIndices : [];
  const visibleReview = filter === 'pending' || filter === 'review' ? reviewNewIndices : [];
  const visibleInDB = filter === 'in_db' ? inDBIndices : [];

  return (
    <>
      <div className="tui-filter-bar" role="group" aria-label="Filter candidates by status">
        <button type="button" className={`tui-filter-chip${filter === 'pending' ? ' tui-filter-chip--active' : ''}`} onClick={() => setFilter('pending')}>
          New ({pendingCount})
        </button>
        <button type="button" className={`tui-filter-chip tui-filter-chip--ok${filter === 'ready' ? ' tui-filter-chip--active' : ''}`} onClick={() => setFilter('ready')}>
          Ready ({readyNewIndices.length})
        </button>
        <button type="button" className={`tui-filter-chip tui-filter-chip--warn${filter === 'review' ? ' tui-filter-chip--active' : ''}`} onClick={() => setFilter('review')}>
          Needs review ({reviewNewIndices.length})
        </button>
        <button type="button" className={`tui-filter-chip${filter === 'in_db' ? ' tui-filter-chip--active' : ''}`} onClick={() => setFilter('in_db')}>
          Saved or possible match ({inDBIndices.length})
        </button>
      </div>

      {readyNewIndices.length > 0 && (filter === 'pending' || filter === 'ready') && (
        <div className="tui-bulk-bar">
          <div className="tui-bulk-left">
            <button type="button" className="tui-bar-btn" disabled={bulkBusy} onClick={toggleAll}>
              {allSelected ? 'Deselect all' : `Select all (${readyNewIndices.length})`}
            </button>
            <span className="tui-dim">
              {unpromotedSelected.length} of {readyNewIndices.length} new ready selected
            </span>
          </div>
          <div className="tui-bulk-right">
            {bulkProgress && <span className="tui-mark-ok">{bulkProgress}</span>}
            <button
              type="button"
              className="tui-promote-btn"
              disabled={bulkBusy || unpromotedSelected.length === 0}
              onClick={() => void promoteAllSelected()}
            >
              {bulkBusy
                ? bulkProgress || 'Promoting…'
                : `Verify & Promote All (${unpromotedSelected.length})`}
            </button>
          </div>
        </div>
      )}
      {bulkError && <p className="tui-err-line">{bulkError}</p>}

      {pendingCount === 0 && filter !== 'in_db' && (
        <p className="tui-dim">All {inDBIndices.length} extracted deals from this source are saved, or may match a saved deal.</p>
      )}

      {visibleReview.length > 0 && (
        <div className="tui-partition tui-partition--warn">
          <div className="tui-partition-head">
            <span className="tui-partition-title tui-partition-title--warn">
              Needs Review · Override &amp; Promote ({visibleReview.length})
            </span>
            <span className="tui-mark tui-mark-warn">!</span>
          </div>
          <div className="tui-candidates">
            {visibleReview.map(idx => (
              <CompareCandidateCard
                key={`${doc.id}-${idx}`}
                docID={doc.id}
                index={idx}
                candidate={doc.candidates[idx]}
                busy={busy || bulkBusy}
                defaultScope={defaultScope}
                selected={selected.has(idx)}
                externalPromoted={promoted.has(idx)}
                onToggleSelect={() => toggleOne(idx)}
                onPromoted={() => {
                  setPromoted(prev => new Set(prev).add(idx));
                  onChanged(doc.id);
                }}
                onDeepCheck={onDeepCheck}
              />
            ))}
          </div>
        </div>
      )}

      {visibleReady.length > 0 && (
        <div className="tui-partition tui-partition--ok">
          <div className="tui-partition-head">
            <span className="tui-partition-title tui-partition-title--ok">
              Ready to Promote ({visibleReady.length})
            </span>
            <span className="tui-mark tui-mark-ok">✓</span>
          </div>
          <div className="tui-candidates">
            {visibleReady.map(idx => (
              <CompareCandidateCard
                key={`${doc.id}-${idx}`}
                docID={doc.id}
                index={idx}
                candidate={doc.candidates[idx]}
                busy={busy || bulkBusy}
                defaultScope={defaultScope}
                selected={selected.has(idx)}
                externalPromoted={promoted.has(idx)}
                onToggleSelect={() => toggleOne(idx)}
                onPromoted={() => {
                  setPromoted(prev => new Set(prev).add(idx));
                  onChanged(doc.id);
                }}
                onDeepCheck={onDeepCheck}
              />
            ))}
          </div>
        </div>
      )}

      {visibleInDB.length > 0 && (
        <div className="tui-partition">
          <div className="tui-partition-head">
            <span className="tui-partition-title tui-dim">
              Saved · Possible match ({visibleInDB.length})
            </span>
            <span className="tui-mark tui-mark-ok">✓</span>
          </div>
          <div className="tui-candidates">
            {visibleInDB.map(idx => (
              <div key={`${doc.id}-db-${idx}`} className="tui-candidate tui-candidate-dismissed">
                <span>
                  <strong className="tui-verb">{doc.candidates[idx].listing.observed_merchant}</strong>
                  {' · '}
                  <span className="tui-dim">{doc.candidates[idx].listing.offer_summary}</span>
                </span>
                {doc.candidates[idx].db_match === 'possible' && doc.candidates[idx].citations && !doc.candidates[idx].error && !addedOffers.has(idx) && (
                  <button type="button" className="tui-link-btn" disabled={bulkBusy} onClick={() => void addAnotherOffer(idx)}>
                    Add as another offer
                  </button>
                )}
                <span className={doc.candidates[idx].db_match === 'possible' && !addedOffers.has(idx) ? 'tui-dim' : 'tui-mark-ok'}>
                  {addedOffers.has(idx) ? 'Added ✓' : doc.candidates[idx].db_match === 'possible' ? 'Possible match' : 'Saved ✓'}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </>
  );
}

function PageOverride({ busy, onOverride }: { busy: boolean; onOverride: (reason: string) => void }) {
  const username = useContext(UsernameContext);
  const [reason, setReason] = useState('');
  return (
    <>
      <input
        className="tui-override-input"
        aria-label="Why read this page anyway"
        placeholder="why read it anyway? (required)"
        maxLength={500}
        value={reason}
        disabled={busy}
        onChange={e => setReason(e.target.value)}
      />
      <span className="tui-dim">as {username}</span>
      <button type="button" className="tui-promote-btn" disabled={busy || reason.trim() === ''} onClick={() => onOverride(reason.trim())}>
        Override page check &amp; extract →
      </button>
    </>
  );
}

function StageInspector({
  doc,
  stage,
  prompts,
  timezone,
  busy,
  onDeepCheck,
  onBypassGate,
  onChanged,
  onFollowLinks,
  linksPerRun,
}: {
  doc: SourceDocument;
  stage: StageKey;
  prompts?: SourcePrompts;
  timezone: string;
  busy: boolean;
  onDeepCheck: (detailURL: string, merchant: string) => void;
  onBypassGate: (sourceURL: string, reason: string) => void;
  onChanged: (docID: string) => void;
  onFollowLinks: (sourceURL: string) => void;
  linksPerRun: number;
}) {
  const pct = doc.gate_confidence != null ? Math.round(doc.gate_confidence * 100) : null;
  const gateState: StageState = doc.outcome === 'irrelevant' ? 'fail' : doc.gate_provider ? 'ok' : 'skip';

  switch (stage) {
    case 'verify_url':
      return (
        <div className="tui-inspector-body">
          <div className="tui-inspector-head">
            <span className="tui-verb">VerifyURL</span>
            <span className="tui-dim">URL &amp; HTTP policy gate</span>
          </div>
          <dl className="tui-kv">
            <dt>outcome</dt><dd>{OUTCOME_LABELS[doc.outcome]}</dd>
            <dt>canonical</dt><dd><a href={doc.canonical_url} target="_blank" rel="noopener noreferrer">{doc.canonical_url} ↗</a></dd>
            {doc.canonical_url !== doc.original_url && (
              <>
                <dt>original</dt><dd>{doc.original_url}</dd>
              </>
            )}
            <dt>publisher</dt><dd>{doc.publisher}</dd>
            <dt>first_seen</dt><dd>{formatTime(doc.first_seen_at, timezone)}</dd>
            <dt>last_checked</dt><dd>{formatTime(doc.last_checked_at, timezone)}</dd>
            {doc.publisher_modified_at && (
              <>
                <dt>modified</dt><dd>{formatTime(doc.publisher_modified_at, timezone)}</dd>
              </>
            )}
          </dl>
          {doc.last_error && (doc.outcome === 'fetch_failed' || doc.outcome === 'unsupported') && (
            <div className="tui-error-box">
              <div className="tui-col-label">Failure detail</div>
              <p className="tui-err-line">{doc.last_error}</p>
            </div>
          )}
        </div>
      );

    case 'extract':
      return (
        <div className="tui-inspector-body">
          <div className="tui-inspector-head">
            <span className="tui-verb">Extract</span>
            <a href={doc.canonical_url} target="_blank" rel="noopener noreferrer" className="tui-source-cta">
              Open live source ↗
            </a>
          </div>
          <dl className="tui-kv">
            <dt>size</dt><dd>{formatBytes(doc.content_bytes)}</dd>
            <dt>sha256</dt><dd>{doc.content_hash || '—'}</dd>
            <dt>source</dt><dd><a href={doc.canonical_url} target="_blank" rel="noopener noreferrer">{doc.canonical_url} ↗</a></dd>
          </dl>
          {doc.text_preview ? (
            <div className="tui-artifact-box tui-artifact-centerpiece">
              <div className="tui-col-label">cleaned_text artifact ({formatBytes(doc.content_bytes)} immutable in Postgres)</div>
              <pre>{doc.text_preview}{doc.content_bytes && doc.content_bytes > doc.text_preview.length ? '\n…' : ''}</pre>
            </div>
          ) : (
            <p className="tui-dim">No cleaned_text cached for this run.</p>
          )}
        </div>
      );

    case 'verify_content':
      return (
        <div className="tui-inspector-body">
          <div className="tui-inspector-head">
            <span className="tui-verb">VerifyContent</span>
            <span className="tui-dim">System 1 intent gate ({doc.gate_provider || 'not run'})</span>
          </div>
          <dl className="tui-kv">
            <dt>provider</dt><dd>{doc.gate_provider || '—'}</dd>
            <dt>kind</dt><dd>{doc.gate_kind || '—'}</dd>
            <dt>confidence</dt><dd>{pct != null ? `${pct}%` : '—'}</dd>
            <dt>verdict</dt><dd>{doc.outcome === 'irrelevant' ? 'blocked (irrelevant)' : doc.gate_provider ? 'passed' : 'skipped'}</dd>
          </dl>
          {pct != null && (
            <div className="tui-meter" aria-label={`Confidence ${pct}%`}>
              <div className={`tui-meter-fill tui-fill-${gateState}`} style={{ width: `${Math.max(4, Math.min(100, pct))}%` }} />
            </div>
          )}
          {doc.outcome === 'irrelevant' && (
            <div className="tui-bulk-bar">
              <span className="tui-dim">System 1 blocked this page as off-topic. An override reads it anyway; each offer is still checked.</span>
              <PageOverride busy={busy} onOverride={reason => onBypassGate(doc.canonical_url, reason)} />
            </div>
          )}
          {doc.human_override && (
            <p className="tui-warn-line">
              Overridden by {doc.human_override.username} · {formatTime(doc.human_override.at, timezone)} · {doc.human_override.reason}
              {doc.human_override.problem && ` (${doc.human_override.problem})`}
            </p>
          )}
          {doc.gate_provider && (
            <div className="tui-artifact-box">
              <div className="tui-col-label">SourceGateResult response</div>
              <pre>{JSON.stringify({
                provider: doc.gate_provider,
                relevant: doc.outcome !== 'irrelevant',
                is_deal_source: doc.gate_confidence,
                source_kind: doc.gate_kind || null,
              }, null, 2)}</pre>
            </div>
          )}
          {prompts?.gate_prompt && (
            <details className="tui-raw-json">
              <summary>System 1 gate prompt</summary>
              <pre>{prompts.gate_prompt}</pre>
            </details>
          )}
        </div>
      );

    case 'normalize':
      return (
        <div className="tui-inspector-body">
          <div className="tui-inspector-head">
            <span className="tui-verb">Normalize</span>
            <span className="tui-dim">System 2 schema-enforced JSON + verbatim grounding</span>
          </div>
          <dl className="tui-kv">
            <dt>status</dt>
            <dd>
              <span className={
                doc.outcome === 'candidates_produced'
                  ? 'tui-mark-ok'
                  : doc.outcome === 'extraction_failed' || (doc.outcome === 'pending' && doc.run_state === 'interrupted')
                    ? 'tui-err-line'
                    : 'tui-verb'
              }>
                {doc.outcome === 'pending' && doc.run_state === 'interrupted' ? 'Interrupted' : OUTCOME_LABELS[doc.outcome]} ({doc.outcome})
              </span>
            </dd>
            <dt>reason</dt>
            <dd>
              {doc.last_error
                ? doc.last_error
                : doc.outcome === 'no_candidates'
                  ? `Claude checked ${formatBytes(doc.content_bytes)}${doc.gate_provider === 'human_override' ? ' after human gate override' : ''} and returned 0 grounded offers.`
                  : doc.outcome === 'candidates_produced'
                    ? `Extracted ${doc.candidates.length} candidate(s) via ${doc.extraction_method || 'claude'}${doc.gate_provider === 'human_override' ? ' (human gate override)' : ''}.`
                    : doc.outcome === 'pending'
                      ? doc.run_state === 'interrupted'
                        ? 'The page was closed or the server stopped before this check finished.'
                        : 'Waiting for this stage to finish.'
                      : OUTCOME_LABELS[doc.outcome]}
            </dd>
            <dt>source</dt><dd><a href={doc.canonical_url} target="_blank" rel="noopener noreferrer">{doc.canonical_url} ↗</a></dd>
            <dt>gate</dt><dd>{doc.gate_provider || 'none'}{doc.gate_kind ? ` · ${doc.gate_kind}` : ''}</dd>
            <dt>method</dt><dd>{doc.extraction_method || 'none'}</dd>
            <dt>extracted</dt><dd>{formatTime(doc.last_extracted_at, timezone)}</dd>
            <dt>offers</dt><dd>{doc.candidates.length > 0 ? tallyText(tallyOffers(doc)) : '0 found'}</dd>
            {doc.coverage && (
              <>
                <dt>coverage</dt>
                <dd>{doc.coverage.cited} of {doc.coverage.blocks} text blocks cited by an offer</dd>
              </>
            )}
            {doc.focus_merchant && (
              <>
                <dt>focus</dt><dd>{doc.focus_merchant}</dd>
              </>
            )}
            {doc.links && doc.links.total > 0 && (
              <>
                <dt>child links</dt>
                <dd>
                  {doc.links.total} found · {doc.links.followed} checked
                  {doc.links.failed > 0 ? ` (${doc.links.failed} failed)` : ''}
                </dd>
              </>
            )}
          </dl>
          {doc.coverage && doc.coverage.uncited.length > 0 && (
            <details className="tui-raw-json">
              <summary>Not cited by any offer ({doc.coverage.uncited.length} blocks). Skim for missed offers</summary>
              <ul className="tui-uncited">
                {doc.coverage.uncited.map(b => <li key={b.id}><span className="tui-dim">{b.id}</span> {b.text}</li>)}
              </ul>
            </details>
          )}
          {doc.links && doc.links.followed < doc.links.total && (
            <div className="tui-bulk-bar">
              <span className="tui-dim">{doc.links.total - doc.links.followed} child links not checked yet. Each one can use a Claude call.</span>
              <button
                type="button"
                className="tui-promote-btn"
                disabled={busy}
                onClick={() => onFollowLinks(doc.canonical_url)}
              >
                Follow next {Math.min(linksPerRun, doc.links.total - doc.links.followed)} →
              </button>
            </div>
          )}
          {doc.last_error && doc.outcome === 'extraction_failed' && (
            <div className="tui-error-box">
              <div className="tui-col-label">Failure detail</div>
              <p className="tui-err-line">{doc.last_error}</p>
            </div>
          )}
          {doc.issues.length > 0 && (
            <details className="tui-warn-box" open={doc.issues.some(i => i.level === 'run' || i.level === 'section')}>
              <summary>
                Issues ·{' '}
                {ISSUE_LEVELS.map(level => [level, doc.issues.filter(i => i.level === level).length] as const)
                  .filter(([, count]) => count > 0)
                  .map(([level, count]) => `${count} ${level}`)
                  .join(' · ')}
              </summary>
              <ul className="tui-warn-list">
                {doc.issues.map((issue, i) => (
                  <li key={i}>
                    <strong>{issue.level}</strong> · {issue.merchant ? `${issue.merchant}: ` : ''}
                    {issue.field ? `${issue.field} — ` : ''}{issue.detail}
                  </li>
                ))}
              </ul>
            </details>
          )}
          {(doc.normalize_prompt || prompts?.normalize_prompt) && (
            <details className="tui-raw-json">
              <summary>System 2 prompt</summary>
              <pre>{doc.normalize_prompt || prompts?.normalize_prompt}</pre>
            </details>
          )}
          {prompts?.normalize_schema !== undefined && (
            <details className="tui-raw-json">
              <summary>Enforced JSON schema (enums &amp; types)</summary>
              <pre>{JSON.stringify(prompts.normalize_schema, null, 2)}</pre>
            </details>
          )}
          {doc.candidates.length > 0 ? (() => {
            const errorCands = doc.candidates.map((c, idx) => ({ c, idx })).filter(({ c }) => c.state === 'error');
            const warnCands = doc.candidates.map((c, idx) => ({ c, idx })).filter(({ c }) => c.state === 'incomplete');
            const okCands = doc.candidates.map((c, idx) => ({ c, idx })).filter(({ c }) => c.state === 'complete');

            const renderGroup = (
              title: string,
              tone: 'fail' | 'warn' | 'ok',
              items: Array<{ c: SourceCandidate; idx: number }>,
            ) => {
              if (items.length === 0) return null;
              return (
                <div className={`tui-partition tui-partition--${tone}`}>
                  <div className="tui-partition-head">
                    <span className={`tui-partition-title tui-partition-title--${tone}`}>{title} ({items.length})</span>
                    <span className={`tui-mark tui-mark-${tone}`}>{statusMark(tone)}</span>
                  </div>
                  <div className="tui-candidates">
                    {items.map(({ c, idx }) => {
                      const meta =
                        c.state === 'error'
                          ? c.error || 'grounding failed'
                          : c.state === 'incomplete' && c.missing_fields?.length
                            ? `missing: ${c.missing_fields.join(', ')}`
                            : `${c.listing.category || 'uncategorized'} · ${c.listing.scope || 'unknown scope'}${c.detail_url ? ' · link found' : ''}`;
                      return (
                        <details key={`${doc.id}-norm-${idx}`} className="tui-candidate">
                          <summary className="tui-run-summary">
                            <span className="tui-arrow" aria-hidden="true" />
                            <strong className="tui-verb">{c.listing.observed_merchant}</strong>
                            <span className={`tui-stage-summary${tone === 'fail' ? ' tui-err-text' : ''}`}>{meta}</span>
                            <span className={`tui-mark tui-mark-${tone}`}>{statusMark(tone)}</span>
                          </summary>
                          <div className="tui-leaf">
                            {c.state === 'error' && c.error && <p className="tui-err-line">{c.error}</p>}
                            {c.detail_url && (
                              <p className="tui-dim">
                                detail_url:{' '}
                                <a href={c.detail_url} target="_blank" rel="noopener noreferrer" className="tui-inline-link">
                                  {c.detail_url} ↗
                                </a>
                              </p>
                            )}
                            <pre>{JSON.stringify(c, null, 2)}</pre>
                          </div>
                        </details>
                      );
                    })}
                  </div>
                </div>
              );
            };

            return (
              <div className="tui-partitions">
                {renderGroup('Errors · Grounding Failed', 'fail', errorCands)}
                {renderGroup('Warnings · Incomplete Fields', 'warn', warnCands)}
                {renderGroup('Complete · Ready', 'ok', okCands)}
              </div>
            );
          })() : (
            <p className="tui-dim">No normalized candidates ({OUTCOME_LABELS[doc.outcome]}).</p>
          )}
        </div>
      );

    case 'promote':
      return (
        <div className="tui-inspector-body">
          <div className="tui-inspector-head">
            <span className="tui-verb">CompareAndPromote</span>
            <span className="tui-dim">Human-in-the-Loop verification → deals</span>
          </div>
          <PromoteCandidateList doc={doc} busy={busy} onDeepCheck={onDeepCheck} onChanged={onChanged} />
        </div>
      );
  }
}

export function SourceIntake({
  onClose,
  embedded = false,
  initialURL = '',
}: {
  onClose?: () => void;
  embedded?: boolean;
  initialURL?: string;
}) {
  const [enabled, setEnabled] = useState<boolean | undefined>();
  const [timezone, setTimezone] = useState<string>('UTC');
  const [settings, setSettings] = useState<IntakeSettings>();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [selectedModel, setSelectedModel] = useState<string>('');
  const [prompts, setPrompts] = useState<SourcePrompts>();
  const [runs, setRuns] = useState<IntakeRun[]>([]);
  const [runFilter, setRunFilter] = useState<'all' | 'ok' | 'warn' | 'fail'>('all');
  const [searchingWeb, setSearchingWeb] = useState(false);
  const [webSearchError, setWebSearchError] = useState('');
  const [webResults, setWebResults] = useState<{ area_label: string; sources: Array<{ title: string; url: string; reason: string; already_registered: boolean }> } | null>(null);
  const [expandedRuns, setExpandedRuns] = useState<Record<string, boolean>>({});
  const [selectedRunKey, setSelectedRunKey] = useState<string>('');
  const [selectedStage, setSelectedStage] = useState<StageKey>('verify_url');
  const [url, setURL] = useState(initialURL);

  useEffect(() => {
    if (initialURL) setURL(initialURL);
  }, [initialURL]);
  const [busy, setBusy] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [loadError, setLoadError] = useState('');

  useEffect(() => {
    if (!busy) return;
    const timer = window.setInterval(() => setNowMs(Date.now()), 250);
    return () => window.clearInterval(timer);
  }, [busy]);

  useEffect(() => {
    if (!onClose) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== 'Escape') return;
      const tag = (event.target as HTMLElement | null)?.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
      onClose?.();
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [onClose]);

  useEffect(() => {
    const controller = new AbortController();
    async function loadHistory() {
      try {
        const response = await fetch(SOURCE_ENDPOINT, { signal: controller.signal });
        if (!response.ok) throw new Error();
        const parsed = parseSourceList(await response.json());
        if (!parsed.ok) {
          if (!controller.signal.aborted) setLoadError(`Contract error: ${parsed.error}`);
          return;
        }
        const data = parsed.value;
        setEnabled(data.enabled);
        if (data.timezone) setTimezone(data.timezone);
        setSettings(data.settings);
        setSelectedModel(data.settings.default_model || data.settings.available_models?.[0] || '');
        setPrompts(data.prompts);
        const loaded: IntakeRun[] = data.documents.map(doc => ({ key: doc.id, status: 'done', doc }));
        setRuns(loaded);
        if (loaded.length > 0) {
          setSelectedRunKey(loaded[0].key);
          setExpandedRuns({ [loaded[0].key]: true });
        }
      } catch {
        if (!controller.signal.aborted) setLoadError('Could not load source documents.');
      }
    }
    void loadHistory();
    return () => controller.abort();
  }, []);

  // Promoting changes what is saved, so read the document again.
  async function refreshDoc(docID: string) {
    try {
      const response = await fetch(SOURCE_ENDPOINT);
      if (!response.ok) return;
      const parsed = parseSourceList(await response.json());
      const doc = parsed.ok ? parsed.value.documents.find(d => d.id === docID) : undefined;
      if (doc) setRuns(prev => prev.map(item => (item.status === 'done' && item.doc.id === docID ? { ...item, doc } : item)));
    } catch {
      // The promotion itself succeeded; the counts catch up on the next load.
    }
  }

  async function submitURL(rawURL: string, opts?: { focusMerchant?: string; depth?: number; bypassGate?: boolean; overrideReason?: string; parentID?: string; followLinks?: boolean }) {
    const trimmed = rawURL.trim();
    if (busy || !enabled || !settings || !trimmed) return;
    const silenceSeconds = settings.stream_silence_seconds;
    setBusy(true);
    setLoadError('');

    const runKey = `run-${Date.now()}`;
    const label = opts?.focusMerchant ? `${trimmed} [depth 1 · ${opts.focusMerchant}]` : trimmed;
    setRuns(prev => [{ key: runKey, status: 'running', submittedURL: label, stages: initialLiveStages(), activeStage: 'verify_url' }, ...prev]);
    setSelectedRunKey(runKey);
    const runTimings: Partial<Record<StageKey, number>> = {};
    const childPrefix = `child-${runKey}-`;
    const controller = new AbortController();
    let silent = false;
    let silenceTimer = 0;
    const resetSilenceTimer = () => {
      window.clearTimeout(silenceTimer);
      silenceTimer = window.setTimeout(() => {
        silent = true;
        controller.abort();
      }, silenceSeconds * 1000);
    };

    try {
      resetSilenceTimer();
      const response = await fetch(SOURCE_ENDPOINT, {
        method: 'POST',
        signal: controller.signal,
        headers: {
          'Content-Type': 'application/json',
          Accept: 'text/event-stream',
        },
        body: JSON.stringify({
          url: trimmed,
          ...(selectedModel ? { model: selectedModel } : {}),
          ...(opts?.focusMerchant ? { focus_merchant: opts.focusMerchant } : {}),
          ...(opts?.depth ? { depth: opts.depth } : {}),
          ...(opts?.bypassGate ? { bypass_gate: true, override_reason: opts.overrideReason ?? '' } : {}),
          ...(opts?.parentID ? { parent_id: opts.parentID } : {}),
          ...(opts?.followLinks ? { follow_links: true } : {}),
        }),
      });
      if (!response.ok) {
        const problem: { error?: string } = await response.json().catch(() => ({}));
        const message = problem.error || 'Could not check this source.';
        setRuns(prev => prev.map(item => (item.key === runKey
          ? { key: runKey, status: 'error', submittedURL: trimmed, message }
          : item)));
        return;
      }

      const contentType = response.headers.get('Content-Type') || '';
      if (contentType.includes('text/event-stream') && response.body) {
        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        let buffer = '';

        const handleEvent = (ev: StageEvent) => {
          // Children share a publisher, so a run is identified by its submitted URL. Depth alone
          // is not enough: a manual deep-check is depth 1 but is the run the reviewer started.
          const isChild = (ev.depth ?? 0) > 0 && !opts?.depth;
          const childURL = ev.url || ev.source || 'child link';
          const targetKey = isChild ? `${childPrefix}${childURL}` : runKey;
          if (ev.stage === 'error' && isChild) {
            const failedChild: IntakeRun = {
              key: targetKey, status: 'error', submittedURL: childURL, message: ev.summary, parentID: ev.parent_id,
            };
            setRuns(prev => [...prev.filter(item => item.key !== targetKey), failedChild]);
            return;
          }
          if (ev.stage === 'links') {
            const updated = ev.document;
            if (updated) {
              setRuns(prev => prev.map(item => (item.status === 'done' && item.doc.id === updated.id
                ? { ...item, doc: updated }
                : item)));
            } else {
              setLoadError(ev.summary);
            }
            return;
          }
          if (ev.stage === 'error') {
            setRuns(prev => prev.map(item => (item.key === runKey
              ? { key: runKey, status: 'error', submittedURL: trimmed, message: ev.summary || 'Source check failed.' }
              : item)));
            return;
          }
          if (ev.stage === 'done' && ev.document) {
            const checked = ev.document;
            const doneKey = `${checked.id}-${checked.last_checked_at}`;
            if (isChild) {
              setRuns(prev => {
                const filtered = prev.filter(item =>
                  item.key !== targetKey && !(item.status === 'done' && item.doc.id === checked.id));
                return [...filtered, { key: doneKey, status: 'done', doc: checked }];
              });
              return;
            }
            const savedTimings = { ...runTimings };
            setRuns(prev => {
              const filtered = prev.filter(item =>
                item.key !== runKey && !(item.status === 'done' && item.doc.id === checked.id));
              return [{ key: doneKey, status: 'done', doc: checked, timings: savedTimings }, ...filtered];
            });
            setSelectedRunKey(doneKey);
            setExpandedRuns(prev => ({ ...prev, [doneKey]: true }));
            setSelectedStage(opts?.followLinks ? 'normalize' : checked.candidates.length > 0 ? 'promote' : checked.outcome === 'extraction_failed' ? 'normalize' : 'verify_content');
            setURL('');
            return;
          }
          const stageKey = ev.stage as StageKey;
          if (!isChild) {
            if (ev.elapsed_ms !== undefined) runTimings[stageKey] = ev.elapsed_ms;
            if (ev.document) setSelectedStage(stageKey);
          }
          const stamp = Date.now();
          setRuns(prev => {
            const exists = prev.some(item => item.key === targetKey);
            const updateStages = (stages: LiveStage[]) =>
              stages.map(s => (s.key === stageKey
                ? {
                    ...s,
                    state: ev.state,
                    summary: ev.summary,
                    startedAt: ev.state === 'running' ? stamp : s.startedAt,
                    elapsedMs: ev.elapsed_ms,
                  }
                : s));
            if (!exists && isChild) {
              return [
                ...prev,
                {
                  key: targetKey,
                  status: 'running',
                  submittedURL: childURL,
                  parentID: ev.parent_id,
                  stages: updateStages(initialLiveStages()),
                  activeStage: stageKey,
                  partialDoc: ev.document,
                },
              ];
            }
            return prev.map(item => {
              if (item.key !== targetKey || item.status !== 'running') return item;
              return {
                ...item,
                activeStage: stageKey,
                stages: updateStages(item.stages),
                partialDoc: ev.document ?? item.partialDoc,
              };
            });
          });
        };

        while (true) {
          const { done, value } = await reader.read();
          resetSilenceTimer();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          const frames = buffer.split('\n\n');
          buffer = frames.pop() ?? '';
          for (const frame of frames) {
            const dataLine = frame.split('\n').find(line => line.startsWith('data:'));
            if (!dataLine) continue;
            try {
              const parsedEv = parseStageEvent(JSON.parse(dataLine.slice(5).trim()));
              if (!parsedEv.ok) {
                setLoadError(`Stream contract error: ${parsedEv.error}`);
                continue;
              }
              handleEvent(parsedEv.value);
            } catch {
              setLoadError('Stream contract error: malformed SSE JSON frame');
            }
          }
        }
        return;
      }

      const parsedDoc = parseSourceDocument(await response.json());
      if (!parsedDoc.ok) {
        setRuns(prev => prev.map(item => (item.key === runKey
          ? { key: runKey, status: 'error', submittedURL: trimmed, message: `Contract error: ${parsedDoc.error}` }
          : item)));
        return;
      }
      const checked = parsedDoc.value;
      const doneKey = `${checked.id}-${checked.last_checked_at}`;
      setRuns(prev => {
        const filtered = prev.filter(item =>
          item.key !== runKey && !(item.status === 'done' && item.doc.id === checked.id));
        return [{ key: doneKey, status: 'done', doc: checked }, ...filtered];
      });
      setSelectedRunKey(doneKey);
      setSelectedStage(checked.candidates.length > 0 ? 'promote' : 'verify_content');
      setURL('');
    } catch {
      setRuns(prev => prev.map(item => (item.key === runKey
        ? { key: runKey, status: 'error', submittedURL: trimmed, message: 'Network error checking source.' }
        : item)));
    } finally {
      window.clearTimeout(silenceTimer);
      // Nothing can update these cards once the stream is gone, so none may stay 'running'.
      const message = silent
        ? `Failed: no response from the server for ${silenceSeconds}s.`
        : 'Failed: the connection ended before this check finished.';
      setRuns(prev => prev.map(item => (
        item.status === 'running' && (item.key === runKey || item.key.startsWith(childPrefix))
          ? { key: item.key, status: 'error', submittedURL: item.submittedURL, message, parentID: item.parentID }
          : item)));
      setBusy(false);
    }
  }

  async function runWebQuery(query: string) {
    setSearchingWeb(true);
    setWebSearchError('');
    try {
      const res = await fetch('/api/sources/discover', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ query }),
      });
      if (!res.ok) {
        const problem: { error?: string } = await res.json().catch(() => ({}));
        setWebSearchError(problem.error || 'Could not run web search.');
        return;
      }
      setWebResults(await res.json());
    } catch {
      setWebSearchError('Network error running web search.');
    } finally {
      setSearchingWeb(false);
    }
  }

  // Children are listed directly under the page whose link produced them.
  const parentIDOf = (r: IntakeRun) => (r.status === 'done' ? r.doc.parent_id : r.parentID) || '';
  const topDocIDs = new Set(runs.flatMap(r => (r.status === 'done' && !r.doc.depth ? [r.doc.id] : [])));
  const isNested = (r: IntakeRun) =>
    topDocIDs.has(parentIDOf(r)) && !(r.status === 'done' && !r.doc.depth);
  const orderedRuns = runs.filter(r => !isNested(r)).flatMap(r => [
    r,
    ...(r.status === 'done' ? runs.filter(c => isNested(c) && parentIDOf(c) === r.doc.id) : []),
  ]);

  const activeRun = runs.find(r => r.key === selectedRunKey) ?? runs[0];

  const content = (
    <section className={embedded ? 'tui-embedded tui-shell' : 'tui-modal tui-shell'}>
      <div className="tui-bar">
        <div className="tui-bar-left">
          <span className="tui-bar-title">source-intake pipeline</span>
        </div>
        <div className="tui-bar-right">
          {settings && (
            <>
              <span className="tui-setting-summary" title="Active pipeline settings">
                {settings.gate_provider || 'deterministic'} · {selectedModel || settings.default_model || 'no-model'} · {timezone}
              </span>
              <button
                type="button"
                className={`tui-bar-btn${settingsOpen ? ' tui-bar-btn--active' : ''}`}
                aria-label="Pipeline settings"
                aria-expanded={settingsOpen}
                onClick={() => setSettingsOpen(v => !v)}
              >
                ⚙
              </button>
            </>
          )}
          {onClose && (
            <button type="button" className="tui-bar-btn" onClick={onClose} aria-label="Back to map">
              {embedded ? '← Back to Map' : 'Esc ✕'}
            </button>
          )}
        </div>
      </div>

        {settingsOpen && settings && (
          <div className="tui-settings-drawer" role="region" aria-label="Pipeline configuration">
            <div className="tui-setting-field">
              <span className="tui-col-label">System 1 Gate</span>
              <span>{settings.gate_provider || 'deterministic'}</span>
            </div>
            {settings.available_models && settings.available_models.length > 0 && (
              <label className="tui-setting-field">
                <span className="tui-col-label">System 2 Model</span>
                <select
                  aria-label="Normalize model"
                  value={selectedModel}
                  disabled={busy}
                  onChange={e => setSelectedModel(e.target.value)}
                >
                  {settings.available_models.map(m => <option key={m} value={m}>{m}</option>)}
                </select>
              </label>
            )}
            <div className="tui-setting-field">
              <span className="tui-col-label">Timezone</span>
              <span>{timezone}</span>
            </div>
          </div>
        )}

        <form
          className="tui-composer"
          onSubmit={event => {
            event.preventDefault();
            const trimmed = url.trim();
            if (!trimmed || busy || searchingWeb) return;
            if (/^https?:\/\//i.test(trimmed)) {
              void submitURL(trimmed);
            } else {
              void runWebQuery(trimmed);
            }
          }}
        >
          <div className="tui-input-row">
            <span className="tui-prompt" aria-hidden="true">&gt;</span>
            <input
              id="source-url"
              aria-label="Public source URL or web search query"
              type="text"
              placeholder="paste https://... URL or type a web search query (e.g. Veterans Day free meals Austin)"
              required
              maxLength={2048}
              value={url}
              onChange={event => setURL(event.target.value)}
              disabled={busy || searchingWeb || !enabled}
            />
            <button type="submit" className="tui-run-btn" disabled={busy || searchingWeb || !enabled}>
              {busy ? 'Running…' : searchingWeb ? 'Searching…' : /^https?:\/\//i.test(url.trim()) ? 'Run pipeline' : 'Search / Run'}
            </button>
          </div>
          <div className="tui-examples" aria-label="Example source URLs">
            {EXAMPLE_SOURCES.map(example => (
              <button
                key={example.url}
                type="button"
                className="tui-chip"
                disabled={busy || !enabled}
                onClick={() => setURL(example.url)}
              >
                {example.label}
              </button>
            ))}
          </div>
        </form>

        <div role="status">
          {enabled === false && <p className="tui-dim">Source intake requires the database.</p>}
          {loadError && <p className="tui-err-line">{loadError}</p>}
          {webSearchError && <p className="tui-err-line">{webSearchError}</p>}
        </div>

        {webResults && (
          <div className="tui-contract-box" role="region" aria-label="Top web search results">
            <div className="tui-inspector-head">
              <span className="tui-verb">Top web leads · {webResults.area_label} ({webResults.sources.length})</span>
              <button type="button" className="tui-link-btn" onClick={() => setWebResults(null)}>Hide</button>
            </div>
            {webResults.sources.length === 0 ? (
              <p className="tui-dim">No public deal URLs found for this query.</p>
            ) : (
              <div className="tui-candidates">
                {webResults.sources.map(src => (
                  <div key={src.url} className="tui-candidate-head">
                    <div style={{ minWidth: 0 }}>
                      <a href={src.url} target="_blank" rel="noopener noreferrer" className="tui-inline-link">
                        {src.title || src.url} ↗
                      </a>
                      <div className="tui-dim">{src.reason}</div>
                    </div>
                    {src.already_registered ? (
                      <span className="tui-mark-ok">In DB ✓</span>
                    ) : (
                      <button
                        type="button"
                        className="tui-run-btn"
                        disabled={busy}
                        onClick={() => {
                          setURL(src.url);
                          void submitURL(src.url);
                        }}
                      >
                        Run pipeline →
                      </button>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        )}

        <div className="tui-modal-grid">
          <aside className="tui-pipeline-pane" aria-label="Pipeline runs and stages">
            {runs.length > 0 && (() => {
              const classifyRun = (r: IntakeRun): 'ok' | 'warn' | 'fail' => {
                if (r.status === 'error') return 'fail';
                if (r.status === 'running') return 'ok';
                const st = deriveStages(r.doc, r.timings);
                if (st.some(s => s.state === 'fail')) return 'fail';
                if (st.some(s => s.state === 'warn')) return 'warn';
                return 'ok'; // includes runs still waiting for a decision
              };
              const okCount = runs.filter(r => classifyRun(r) === 'ok').length;
              const warnCount = runs.filter(r => classifyRun(r) === 'warn').length;
              const failCount = runs.filter(r => classifyRun(r) === 'fail').length;
              return (
                <div className="tui-filter-bar" role="group" aria-label="Filter pipeline runs">
                  <button type="button" className={`tui-filter-chip${runFilter === 'all' ? ' tui-filter-chip--active' : ''}`} onClick={() => setRunFilter('all')}>
                    All ({runs.length})
                  </button>
                  <button type="button" className={`tui-filter-chip tui-filter-chip--ok${runFilter === 'ok' ? ' tui-filter-chip--active' : ''}`} onClick={() => setRunFilter('ok')}>
                    No problems ({okCount})
                  </button>
                  <button type="button" className={`tui-filter-chip tui-filter-chip--warn${runFilter === 'warn' ? ' tui-filter-chip--active' : ''}`} onClick={() => setRunFilter('warn')}>
                    Warn ({warnCount})
                  </button>
                  <button type="button" className={`tui-filter-chip tui-filter-chip--fail${runFilter === 'fail' ? ' tui-filter-chip--active' : ''}`} onClick={() => setRunFilter('fail')}>
                    Errors ({failCount})
                  </button>
                </div>
              );
            })()}
            {runs.length === 0 && enabled && !loadError && (
              <p className="tui-dim">Submit a public URL above to run the 5-stage contract pipeline.</p>
            )}
            {orderedRuns.filter(run => {
              if (runFilter === 'all' || run.status === 'running') return true;
              if (run.status === 'error') return runFilter === 'fail';
              const st = deriveStages(run.doc, run.timings);
              const tone = st.some(s => s.state === 'fail') ? 'fail' : st.some(s => s.state === 'warn') ? 'warn' : 'ok';
              return tone === runFilter;
            }).map(run => {
              const isSelectedRun = activeRun?.key === run.key;
              const childClass = isNested(run) ? ' tui-run-block--child' : '';
              if (run.status === 'running') {
                return (
                  <div key={run.key} className={`tui-run-block tui-run-block--active${childClass}`}>
                    <button
                      type="button"
                      className="tui-run-summary"
                      onClick={() => setSelectedRunKey(run.key)}
                    >
                      <span className="tui-spinner" aria-label="running" />
                      <span className="tui-verb">{run.submittedURL}</span>
                    </button>
                    <div className="tui-stage-list">
                      {run.stages.map(stage => {
                        const liveMs = stage.elapsedMs ?? (stage.state === 'running' && stage.startedAt ? Math.max(0, nowMs - stage.startedAt) : undefined);
                        const active = isSelectedRun && selectedStage === stage.key;
                        return (
                          <button
                            key={stage.key}
                            type="button"
                            className={`tui-stage-btn${active || stage.state === 'running' ? ' tui-stage-btn--active' : ''}`}
                            onClick={() => {
                              setSelectedRunKey(run.key);
                              setSelectedStage(stage.key);
                            }}
                          >
                            <span className="tui-stage-arrow" aria-hidden="true">{active || stage.state === 'running' ? '▾' : '▸'}</span>
                            <span className="tui-stage-label">{stage.title}</span>
                            <span className="tui-stage-summary">{stage.summary}</span>
                            {liveMs !== undefined && <span className="tui-elapsed">{formatDuration(liveMs)}</span>}
                            <StageStatusMark state={stage.state} />
                          </button>
                        );
                      })}
                    </div>
                  </div>
                );
              }
              if (run.status === 'error') {
                return (
                  <div key={run.key} className={`tui-run-block tui-run-block--fail${childClass}`}>
                    <div className="tui-line">
                      <span className="tui-verb">Pipeline</span>
                      <span className="tui-arg">({run.submittedURL})</span>
                      <span className="tui-mark tui-mark-fail">{statusMark('fail')}</span>
                    </div>
                    <p className="tui-err-line">└ {run.message}</p>
                  </div>
                );
              }
              const stages = deriveStages(run.doc, run.timings);
              const isOpen = !!expandedRuns[run.key];
              const runTone: StageState = stages.some(s => s.state === 'fail')
                ? 'fail'
                : stages.some(s => s.state === 'warn')
                  ? 'warn'
                  : stages.some(s => s.state === 'review')
                    ? 'review'
                    : 'ok';
              return (
                <div key={run.key} className={`tui-run-block tui-run-block--${runTone}${isSelectedRun ? ' tui-run-block--active' : ''}${childClass}`}>
                  <button
                    type="button"
                    className="tui-run-summary"
                    aria-expanded={isOpen}
                    onClick={() => {
                      setExpandedRuns(prev => ({ ...prev, [run.key]: !prev[run.key] }));
                      setSelectedRunKey(run.key);
                    }}
                  >
                    <span className="tui-stage-arrow" aria-hidden="true">{isOpen ? '▾' : '▸'}</span>
                    <span className="tui-verb" title={run.doc.canonical_url}>
                      {isNested(run) ? run.doc.focus_merchant || run.doc.canonical_url : run.doc.publisher}
                    </span>
                    {run.doc.run_state === 'interrupted' && <span className="tui-err-text">interrupted</span>}
                    <span className="tui-time">{formatTime(run.doc.last_checked_at, timezone)}</span>
                    <span className={`tui-mark tui-mark-${runTone}`}>{statusMark(runTone)}</span>
                  </button>
                  {isOpen && (
                    <div className="tui-stage-list">
                      {stages.map(stage => {
                        const active = isSelectedRun && selectedStage === stage.key;
                        return (
                          <button
                            key={stage.key}
                            type="button"
                            className={`tui-stage-btn${active ? ' tui-stage-btn--active' : ''}`}
                            onClick={() => {
                              setSelectedRunKey(run.key);
                              setSelectedStage(stage.key);
                            }}
                          >
                            <span className="tui-stage-arrow" aria-hidden="true">{active ? '▾' : '▸'}</span>
                            <span className="tui-stage-label">{stage.title}</span>
                            <span className="tui-stage-summary">{stage.summary}</span>
                            {stage.elapsed && <span className="tui-elapsed">{stage.elapsed}</span>}
                            <StageStatusMark state={stage.state} />
                          </button>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })}
          </aside>

          <section className="tui-inspector-pane" aria-label="Stage artifact inspector">
            {activeRun?.status === 'done' ? (
              <StageInspector
                doc={activeRun.doc}
                linksPerRun={settings?.child_links_per_run ?? 0}
                onFollowLinks={sourceURL => void submitURL(sourceURL, { followLinks: true })}
                stage={selectedStage}
                prompts={prompts}
                timezone={timezone}
                busy={busy}
                onDeepCheck={(detailURL, merchant) => {
                  void submitURL(detailURL, { focusMerchant: merchant, depth: 1, parentID: activeRun.doc.id });
                }}
                onChanged={docID => void refreshDoc(docID)}
                onBypassGate={(sourceURL, reason) => {
                  void submitURL(sourceURL, { bypassGate: true, overrideReason: reason });
                }}
              />
            ) : activeRun?.status === 'running' ? (
              <div className="tui-inspector-body">
                <div className="tui-live-banner">
                  <span className="tui-spinner" aria-hidden="true" />
                  <span>Streaming live: {activeRun.submittedURL}</span>
                </div>
                {activeRun.partialDoc ? (
                  <StageInspector
                    doc={activeRun.partialDoc}
                    linksPerRun={settings?.child_links_per_run ?? 0}
                onFollowLinks={sourceURL => void submitURL(sourceURL, { followLinks: true })}
                    stage={selectedStage}
                    prompts={prompts}
                    timezone={timezone}
                    busy={busy}
                    onDeepCheck={(detailURL, merchant) => {
                      void submitURL(detailURL, { focusMerchant: merchant, depth: 1 });
                    }}
                    onChanged={docID => void refreshDoc(docID)}
                    onBypassGate={(sourceURL, reason) => {
                      void submitURL(sourceURL, { bypassGate: true, overrideReason: reason });
                    }}
                  />
                ) : (
                  <div className="tui-stage-list">
                    {activeRun.stages.map(stage => {
                      const liveMs = stage.elapsedMs ?? (stage.state === 'running' && stage.startedAt ? Math.max(0, nowMs - stage.startedAt) : undefined);
                      return (
                        <div key={stage.key} className="tui-line">
                          <span className="tui-stage-label">{stage.title}</span>
                          <span className="tui-dim">{stage.summary}</span>
                          {liveMs !== undefined && <span className="tui-elapsed">{formatDuration(liveMs)}</span>}
                          <StageStatusMark state={stage.state} />
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            ) : activeRun?.status === 'error' ? (
              <p className="tui-err-line">{activeRun.message}</p>
            ) : (
              <p className="tui-dim">Select any stage on the left to inspect its contract and artifact.</p>
            )}
          </section>
        </div>
      </section>
  );

  const provided = <UsernameContext.Provider value={settings?.username ?? ''}>{content}</UsernameContext.Provider>;
  if (embedded) return provided;

  return (
    <div
      className="tui-modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="Source intake pipeline"
      onClick={event => { if (event.target === event.currentTarget) onClose?.(); }}
    >
      {provided}
    </div>
  );
}
