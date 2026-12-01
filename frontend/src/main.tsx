import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import L from 'leaflet';
import 'leaflet/dist/leaflet.css';
import './styles.css';
import { ErrorBoundary } from './error-boundary';
import { SourceIntake } from './source-intake';
import { TripReport, FOCUS_LABELS, type ReportData, type ReportFocus } from './trip-report';
import { SERVER_ERROR_EVENT, useServerErrorPopup, type ServerErrorDetail } from './notify';

const API = {
  metros: '/api/metros',
  deals: '/api/deals',
  itinerary: '/api/ai/itinerary',
  discoverSources: '/api/sources/discover',
  scanArea: '/api/sources/scan-area',
  geocode: '/api/geocode',
  enrichSocials: '/api/sources/enrich-socials',
  events: '/api/events',
} as const;

const CATEGORY_LABELS = {
  food_drink: 'Food & Drink',
  retail: 'Retail',
  service: 'Service',
  attraction: 'Attraction',
} as const;

const CATEGORY_DESCRIPTIONS: Record<keyof typeof CATEGORY_LABELS, string> = {
  food_drink: 'Restaurants, cafes, bakeries, coffee shops, and bars',
  retail: 'Local shops, apparel, grocery, and sporting goods',
  service: 'Haircuts, car washes, auto care, and dry cleaning',
  attraction: 'Museums, zoos, theme parks, and local tours',
};

const ALL_CATEGORIES = Object.keys(CATEGORY_LABELS) as (keyof typeof CATEGORY_LABELS)[];
const PREFS_STORAGE_KEY = 'raft.preferredCategories';

function loadPreferredCategories(): (keyof typeof CATEGORY_LABELS)[] {
  try {
    const raw = window.localStorage.getItem(PREFS_STORAGE_KEY);
    if (!raw) return [...ALL_CATEGORIES];
    const parsed = JSON.parse(raw);
    if (Array.isArray(parsed)) {
      const valid = parsed.filter((c): c is keyof typeof CATEGORY_LABELS => typeof c === 'string' && c in CATEGORY_LABELS);
      if (valid.length > 0) return valid;
    }
  } catch {
    // ignore storage errors
  }
  return [...ALL_CATEGORIES];
}

const STATUS_LABELS = {
  active: 'Active',
  unverified: 'Unverified',
  conflicting: 'Conflicting',
  retracted: 'Retracted',
} as const;

type Category = keyof typeof CATEGORY_LABELS;
type ListingStatus = keyof typeof STATUS_LABELS;

type Metro = {
  id: string;
  name: string;
  state: string;
  coords: { lat: number; lon: number };
};

type HistoryStrength = 'low' | 'medium' | 'high';

const HISTORY_LABELS: Record<HistoryStrength, string> = { low: 'Low', medium: 'Medium', high: 'High' };

// Rates only the history saved in this app, so the years are always shown with the level.
function HistoryBadge({ strength, years }: { strength?: HistoryStrength; years: number[] }) {
  if (!strength) return null;
  return (
    <span className={`history-badge history-badge--${strength}`} title="Years with an active listing saved in this app. It does not rate the offer or show it was honored. A missing year may just not be collected.">
      History: {HISTORY_LABELS[strength]} · {years.join(', ')}
    </span>
  );
}

type NavigatorDeal = {
  recorded_years: number[];
  history_strength?: HistoryStrength;
  listing_id: string;
  location_id: string;
  business_id: string;
  business_name: string;
  scope: 'national_franchise' | 'local';
  category: Category;
  website_url?: string;
  socials?: { facebook?: string; instagram?: string; x?: string };
  metro: string;
  address: string;
  city: string;
  state: string;
  phone?: string;
  coords: { lat: number; lon: number };
  year: number;
  offer_summary: string;
  time_window: string;
  fulfillment: string;
  id_required: string;
  hours_note: string;
  status: ListingStatus;
  ai_verified?: boolean;
  human_verified?: boolean;
  human_override?: { reason: string; username: string; at: string; problem: string };
  evidence_url?: string;
  source_name?: string;
};

type ItineraryStop = {
  order: number;
  time_window: string;
  business_name: string;
  category: Category;
  offer_summary: string;
  address: string;
  coords: { lat: number; lon: number };
  id_required: string;
  hours_note: string;
  recorded_years: number[];
  history_strength?: HistoryStrength;
  name_matched: boolean;
  location_found_on?: string;
  leg_miles: number;
  opening_hours: string;
  travel_minutes: number;
  arrive_minute: number;
  wait_minutes: number;
  begin_minute: number;
  dwell_minutes: number;
  time_note: string;
  listing_id: string;
  evidence_url: string;
  source_name: string;
};

// One thing the server is doing, or is not doing, while it builds a trip.
type TripStep = { key: string; label: string; state: 'running' | 'ok' | 'warn' | 'fail' | 'skip'; detail: string };
const STEP_MARKS: Record<TripStep['state'], string> = { running: '…', ok: '✓', warn: '!', fail: '✕', skip: '–' };
const STEP_STATE_LABELS: Record<TripStep['state'], string> = { running: 'working', ok: 'done', warn: 'problem', fail: 'failed', skip: 'not checked' };

// Reads server-sent events until the stream ends.
async function readEventStream(body: ReadableStream<Uint8Array>, onEvent: (name: string, data: unknown) => void): Promise<void> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return;
    buffer += decoder.decode(value, { stream: true });
    const frames = buffer.split('\n\n');
    buffer = frames.pop() ?? '';
    for (const frame of frames) {
      const name = frame.split('\n').find(line => line.startsWith('event:'))?.slice(6).trim();
      const data = frame.split('\n').find(line => line.startsWith('data:'))?.slice(5).trim();
      if (name && data) onEvent(name, JSON.parse(data));
    }
  }
}

type PlanFactor = { key: string; label: string; use: 'used' | 'context' | 'not_checked'; detail: string };

// The IDs a person can say they carry. Offers that accept any proof never filter out.
const HELD_ID_LABELS = { military_id: 'Military ID', va_card: 'VA card', dd214: 'DD-214' } as const;
type HeldID = keyof typeof HELD_ID_LABELS;

type PlanConditions = {
  metro: string;
  categories: Category[];
  maxStops: number;
  heldIDs: HeldID[];
  includeUnverified: boolean;
  startTime: string; // "HH:MM"
  reportFocus: ReportFocus;
};

// A trip starts at the chosen metro's center, or wherever the map is looking.
type TripStart = { lat: number; lon: number };

// How far from the start the server looks for stops (ai.NearbyMeters).
const TRIP_SEARCH_METERS = 25_000;

// A clock-hand sweep: a bright line with a trail of thinner slices fading behind it, which
// reads as motion blur. It is drawn in a 200 by 200 box that is stretched over the circle.
function radarSweep(): SVGSVGElement {
  const SLICES = 45;
  const SLICE_DEGREES = 2.4;
  const point = (degrees: number) => {
    const radians = ((degrees - 90) * Math.PI) / 180;
    return `${(100 + 100 * Math.cos(radians)).toFixed(2)} ${(100 + 100 * Math.sin(radians)).toFixed(2)}`;
  };
  const trail = Array.from({ length: SLICES }, (_, i) => {
    const from = -(i + 1) * SLICE_DEGREES;
    // Slices overlap slightly so no seams show between them.
    const to = -i * SLICE_DEGREES + 0.4;
    const opacity = (0.4 * (1 - i / SLICES) ** 1.8).toFixed(3);
    return `<path d="M100 100 L${point(from)} A100 100 0 0 1 ${point(to)} Z" fill-opacity="${opacity}"/>`;
  }).join('');
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 200 200');
  svg.setAttribute('aria-hidden', 'true');
  svg.innerHTML = `<g class="trip-sweep">${trail}<line x1="100" y1="100" x2="100" y2="0"/></g>`;
  return svg;
}

function minuteOfDay(time: string): number {
  const [hours, minutes] = time.split(':').map(Number);
  return hours * 60 + minutes;
}

function clockText(minute: number): string {
  const hours = Math.floor(minute / 60) % 24;
  return `${hours % 12 || 12}:${String(minute % 60).padStart(2, '0')} ${hours < 12 ? 'AM' : 'PM'}`;
}

function toggled<T>(list: T[], item: T): T[] {
  return list.includes(item) ? list.filter(x => x !== item) : [...list, item];
}

type Itinerary = Pick<ReportData, 'funnel' | 'build' | 'checks' | 'highlights' | 'weather'> & {
  location_credit?: string;
  incomplete?: string[];
  factors: PlanFactor[];
  trip_date?: string;
  start?: { lat: number; lon: number };
  total_miles: number;
  metro: string;
  provider: string;
  model_name: string;
  summary: string;
  stops: (ItineraryStop & Pick<ReportData['stops'][number], 'history'>)[];
  google_maps_url: string;
  generated_at: string;
};

type DiscoveredSourceItem = {
  title: string;
  url: string;
  reason: string;
  already_registered: boolean;
};

type DiscoverSourcesResponse = {
  area_label: string;
  sources: DiscoveredSourceItem[];
};

type LocalBusinessLead = {
  name: string;
  category: string;
  address?: string;
  phone?: string;
  opening_hours?: string;
  website_url?: string;
  socials?: { facebook?: string; instagram?: string; x?: string };
  coords: { lat: number; lon: number };
  already_registered: boolean;
  crawlState?: 'idle' | 'queued' | 'crawling' | 'deal' | 'irrelevant' | 'error';
  crawlNote?: string;
}

interface EventStage {
  stage: string;
  status: 'running' | 'ok' | 'warn' | 'error';
  summary: string;
  at: string;
}

interface RetryAction {
  kind: string;
  url?: string;
  query?: string;
  lat?: number;
  lon?: number;
  radius_meters?: number;
  category?: string;
  urls?: string[];
}

interface ToastNotice {
  id: string;
  label: string;
  message: string;
  tone: 'info' | 'warn' | 'error';
  showEvents?: boolean;
}

interface ServerEvent {
  id: string;
  group_id?: string;
  group_label?: string;
  kind: string;
  label: string;
  status: 'running' | 'ok' | 'warn' | 'error';
  detail?: string;
  started_at: string;
  updated_at: string;
  stages?: EventStage[];
  retry?: RetryAction;
};

type ScanAreaResponse = {
  category: string;
  total: number;
  businesses: LocalBusinessLead[];
};

type BgTask = {
  kind: 'web' | 'osm';
  state: 'running' | 'done' | 'error';
  label: string;
  startedAt: number;
  elapsedSec?: number;
  count?: number;
  error?: string;
};

const DEFAULT_CENTER: L.LatLngTuple = [29.4241, -98.4936];
const RADIUS_METERS = 32_186.88; // 20 miles

function normalizeBrandKey(name: string): string {
  return name
    .toLowerCase()
    .replace(/[’'`]/g, '')
    .replace(/&/g, ' and ')
    .replace(/[^a-z0-9\s]/g, ' ')
    .replace(/\b(the|inc|llc|co|corp|restaurant|restaurants|grill and bar|bar and grill|grill|bar|cafe|store|stores|shop|shops|donuts|coffee|express|usa)\b/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

function fullNameKey(name: string): string {
  return name.toLowerCase().replace(/[’'`]/g, '').replace(/&/g, ' and ').replace(/[^a-z0-9]+/g, ' ').trim();
}

// A national brand's branches may add words to its name. A local business must match in full,
// or "The Alamo" would claim "Alamo Cafe" and "Alamo Farms".
function matchDealForLead(leadName: string, allDeals: NavigatorDeal[]): NavigatorDeal | null {
  const local = allDeals.find(d => d.scope === 'local' && fullNameKey(d.business_name) === fullNameKey(leadName));
  if (local) return local;
  const leadKey = normalizeBrandKey(leadName);
  if (!leadKey || leadKey.length < 3) return null;
  let partialMatch: NavigatorDeal | null = null;
  for (const deal of allDeals) {
    if (deal.scope === 'local') continue;
    const dealKey = normalizeBrandKey(deal.business_name);
    if (!dealKey || dealKey.length < 3) continue;
    if (leadKey === dealKey) return deal;
    if (!partialMatch && leadKey.length >= 5 && dealKey.length >= 5) {
      if (leadKey.startsWith(dealKey + ' ') || dealKey.startsWith(leadKey + ' ')) {
        partialMatch = deal;
      }
    }
  }
  return partialMatch;
}

function buildSocialsNode(socials?: { facebook?: string; instagram?: string; x?: string }): HTMLSpanElement | null {
  if (!socials) return null;
  const entries: Array<{ label: string; raw: string; base: string }> = [
    { label: 'Instagram', raw: socials.instagram ?? '', base: 'https://instagram.com/' },
    { label: 'Facebook', raw: socials.facebook ?? '', base: 'https://facebook.com/' },
    { label: 'X', raw: socials.x ?? '', base: 'https://x.com/' },
  ].filter(e => e.raw.trim() !== '');
  if (entries.length === 0) return null;

  const span = document.createElement('span');
  span.className = 'popup-contact';
  entries.forEach((entry, idx) => {
    if (idx > 0) span.append(' · ');
    const a = document.createElement('a');
    const trimmed = entry.raw.trim();
    a.href = /^https?:\/\//i.test(trimmed) ? trimmed : `${entry.base}${trimmed.replace(/^@/, '')}`;
    a.target = '_blank';
    a.rel = 'noopener noreferrer';
    a.textContent = `${entry.label} ↗`;
    span.append(a);
  });
  return span;
}

function routeIcon(label: string, className: string): L.DivIcon {
  return L.divIcon({ className: 'map-pin-wrapper', html: `<span class="${className}">${label}</span>`, iconSize: [26, 26], iconAnchor: [13, 13] });
}

// Built from text nodes, so names and addresses are never read as HTML.
function stopPopup(stop: ItineraryStop): HTMLDivElement {
  const popup = document.createElement('div');
  popup.className = 'place-popup';
  const title = document.createElement('strong');
  title.textContent = `${stop.order}. ${stop.business_name}`;
  popup.append(title);
  const lines = [
    stop.offer_summary,
    stop.address || 'No street address listed',
    stop.opening_hours ? `Usual hours (OpenStreetMap): ${stop.opening_hours}` : 'Opening hours not listed',
    stop.name_matched ? 'Branch matched by name. Offer not confirmed here; call ahead.' : '',
  ];
  for (const text of lines.filter(Boolean)) {
    const line = document.createElement('div');
    line.textContent = text;
    popup.append(line);
  }
  if (/^https?:\/\//i.test(stop.evidence_url)) {
    const link = document.createElement('a');
    link.href = stop.evidence_url;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    link.textContent = 'View deal source ↗';
    popup.insertBefore(link, popup.children[2] ?? null);
  }
  return popup;
}

function dealPopup(deal: NavigatorDeal): HTMLDivElement {
  const popup = document.createElement('div');
  popup.className = 'place-popup';
  popup.tabIndex = -1;

  const title = document.createElement('strong');
  title.textContent = deal.business_name;

  const meta = document.createElement('div');
  meta.className = 'popup-meta';
  const verBadges = [
    deal.human_verified ? 'Human ✓' : '',
    deal.ai_verified ? 'AI ✓' : '',
  ].filter(Boolean);
  const verSuffix = verBadges.length > 0 ? ` · ${verBadges.join(' · ')}` : '';
  meta.textContent = `${STATUS_LABELS[deal.status] ?? deal.status} · ${CATEGORY_LABELS[deal.category] ?? deal.category}${verSuffix}`;

  const summary = document.createElement('p');
  summary.className = 'popup-summary';
  summary.textContent = deal.offer_summary;

  const details = document.createElement('dl');
  details.className = 'popup-details';

  const appendRow = (label: string, content: string | HTMLElement) => {
    const dt = document.createElement('dt');
    dt.textContent = label;
    const dd = document.createElement('dd');
    if (typeof content === 'string') {
      dd.textContent = content;
    } else {
      dd.append(content);
    }
    details.append(dt, dd);
  };

  appendRow('Hours', deal.hours_note || deal.time_window.replace(/_/g, ' '));
  appendRow(
    'Address',
    deal.address ? `${deal.address}, ${deal.city}, ${deal.state}` : 'Participating locations',
  );

  const contact = document.createElement('span');
  contact.className = 'popup-contact';
  if (deal.phone) {
    const tel = document.createElement('a');
    tel.href = `tel:${deal.phone.replace(/[^+\d]/g, '')}`;
    tel.textContent = deal.phone;
    contact.append(tel);
  }
  if (deal.website_url) {
    if (deal.phone) contact.append(' · ');
    const web = document.createElement('a');
    web.href = deal.website_url;
    web.target = '_blank';
    web.rel = 'noopener noreferrer';
    try {
      web.textContent = `${new URL(deal.website_url).hostname.replace(/^www\./, '')} ↗`;
    } catch {
      web.textContent = 'Website ↗';
    }
    contact.append(web);
  }
  if (contact.childNodes.length > 0) {
    appendRow('Contact', contact);
  }
  const socialsNode = buildSocialsNode(deal.socials);
  if (socialsNode) {
    appendRow('Socials', socialsNode);
  }
  if (deal.evidence_url) {
    const srcLink = document.createElement('a');
    srcLink.href = deal.evidence_url;
    srcLink.target = '_blank';
    srcLink.rel = 'noopener noreferrer';
    srcLink.className = 'popup-source-link';
    let host = deal.source_name || 'Verified source';
    try {
      host = deal.source_name || new URL(deal.evidence_url).hostname.replace(/^www\./, '');
    } catch {
      // keep fallback label
    }
    srcLink.textContent = `${host} ↗`;
    appendRow('Source', srcLink);
  }

  const navLink = document.createElement('a');
  navLink.className = 'popup-nav-btn';
  navLink.target = '_blank';
  navLink.rel = 'noopener noreferrer';
  const dest = deal.address
    ? `${deal.business_name}, ${deal.address}, ${deal.city}, ${deal.state}`
    : `${deal.coords.lat},${deal.coords.lon}`;
  navLink.href = `https://www.google.com/maps/dir/?api=1&destination=${encodeURIComponent(dest)}`;
  navLink.textContent = 'Navigate in Google Maps ↗';

  popup.append(title, meta, summary, details, navLink);
  return popup;
}

function leadPopup(lead: LocalBusinessLead): HTMLDivElement {
  const popup = document.createElement('div');
  popup.className = 'place-popup';
  popup.tabIndex = -1;

  const title = document.createElement('strong');
  title.textContent = lead.name;

  const meta = document.createElement('div');
  meta.className = 'popup-meta';
  const catLabel = CATEGORY_LABELS[lead.category as Category] ?? lead.category;
  const statusTag = lead.crawlState === 'deal'
    ? 'Deal found ✓'
    : lead.crawlState === 'irrelevant'
      ? 'No Veterans Day offer (Jev)'
      : lead.crawlState === 'crawling'
        ? 'Crawling…'
        : lead.crawlState === 'queued'
          ? 'Queued…'
          : lead.already_registered
          ? 'Already registered'
          : 'Unchecked lead (OSM)';
  meta.textContent = `${catLabel} · ${statusTag}`;

  const details = document.createElement('dl');
  details.className = 'popup-details';
  const appendRow = (label: string, content: string | HTMLElement) => {
    const dt = document.createElement('dt');
    dt.textContent = label;
    const dd = document.createElement('dd');
    if (typeof content === 'string') dd.textContent = content;
    else dd.append(content);
    details.append(dt, dd);
  };

  if (lead.opening_hours) appendRow('Hours', lead.opening_hours);
  if (lead.address) appendRow('Address', lead.address);
  if (lead.phone || lead.website_url) {
    const contact = document.createElement('span');
    contact.className = 'popup-contact';
    if (lead.phone) {
      const tel = document.createElement('a');
      tel.href = `tel:${lead.phone.replace(/[^+\d]/g, '')}`;
      tel.textContent = lead.phone;
      contact.append(tel);
    }
    if (lead.website_url) {
      if (lead.phone) contact.append(' · ');
      const web = document.createElement('a');
      web.href = lead.website_url;
      web.target = '_blank';
      web.rel = 'noopener noreferrer';
      try {
        web.textContent = `${new URL(lead.website_url).hostname.replace(/^www\./, '')} ↗`;
      } catch {
        web.textContent = 'Website ↗';
      }
      contact.append(web);
    }
    appendRow('Contact', contact);
  }
  const socialsNode = buildSocialsNode(lead.socials);
  if (socialsNode) {
    appendRow('Socials', socialsNode);
  }
  if (lead.crawlNote) appendRow('Crawl', lead.crawlNote);

  popup.append(title, meta, details);
  return popup;
}

function App() {
  const mapElement = useRef<HTMLDivElement>(null);
  const mapRef = useRef<L.Map | null>(null);
  const dealsLayer = useRef<L.LayerGroup | null>(null);
  const osmLayer = useRef<L.LayerGroup | null>(null);
  const areaLayer = useRef<L.LayerGroup | null>(null);
  const routeLayer = useRef<L.LayerGroup | null>(null);
  const routeMarkers = useRef(new Map<number, L.Marker>());
  const markers = useRef(new Map<string, L.Marker>());
  const osmMarkers = useRef(new Map<string, L.Marker>());
  const pendingPopupKey = useRef<string | null>(null);

  const [appMode, setAppMode] = useState<'plan' | 'find'>('plan');
  const [metros, setMetros] = useState<Metro[]>([]);
  const [selectedMetro, setSelectedMetro] = useState<string>('');
  const [searchArea, setSearchArea] = useState<L.LatLng | null>(null);
  const [category, setCategory] = useState<Category | 'all'>('all');
  const [hasDealsOnly, setHasDealsOnly] = useState(false);
  const [preferredCategories, setPreferredCategories] = useState<Category[]>(loadPreferredCategories);
  const [prefsOpen, setPrefsOpen] = useState(false);
  const [statusFilter, setStatusFilter] = useState<ListingStatus | 'all'>('all');
  const [deals, setDeals] = useState<NavigatorDeal[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [selectedDealID, setSelectedDealID] = useState<string | null>(null);
  const [selectedChainDeal, setSelectedChainDeal] = useState<NavigatorDeal | null>(null);
  const [mapZoom, setMapZoom] = useState(10);
  const [sidebarView, setSidebarView] = useState<'deals' | 'itinerary'>('deals');
  const [refreshTick, setRefreshTick] = useState(0);

  const [itinerary, setItinerary] = useState<Itinerary | null>(null);
  const [planningRoute, setPlanningRoute] = useState(false);
  // The conditions stay after closing, so a plan can be adjusted and generated again.
  const [planOpen, setPlanOpen] = useState(false);
  const [tripSteps, setTripSteps] = useState<TripStep[]>([]);
  const [planConditions, setPlanConditions] = useState<PlanConditions | null>(null);
  const [routeError, setRouteError] = useState('');
  // The last request as sent, so Try again repeats it even if the map has moved.
  const lastTripRef = useRef<{ conditions: PlanConditions; start: TripStart | undefined } | null>(null);

  const [discovering, setDiscovering] = useState(false);
  const [discoverError, setDiscoverError] = useState('');
  const [discovered, setDiscovered] = useState<DiscoverSourcesResponse | null>(null);
  const [areaQuery, setAreaQuery] = useState('');
  const [geocoding, setGeocoding] = useState(false);
  const [enrichingSocials, setEnrichingSocials] = useState(false);
  const crawlQueueRef = useRef<Array<{ leadKey: string; url: string; name: string }>>([]);
  const activeCrawlsRef = useRef(0);
  const queuedURLsRef = useRef<Set<string>>(new Set());
  const crawlStartedAtRef = useRef(0);
  const crawlDoneRef = useRef(0);
  const crawlDealsRef = useRef(0);
  const [crawlQueueCount, setCrawlQueueCount] = useState(0);
  const [activeCrawlCount, setActiveCrawlCount] = useState(0);
  const [scanRadiusMeters, setScanRadiusMeters] = useState<number>(5000);
  const [eventsOpen, setEventsOpen] = useState(false);
  const [eventsFilter, setEventsFilter] = useState<'all' | 'running' | 'error'>('all');
  const [serverEvents, setServerEvents] = useState<ServerEvent[]>([]);
  const [retryingEventID, setRetryingEventID] = useState<string | null>(null);
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});
  const [expandedSteps, setExpandedSteps] = useState<Record<string, boolean>>({});
  const [toasts, setToasts] = useState<ToastNotice[]>([]);
  const activeRunGroupRef = useRef<{ id: string; label: string } | null>(null);

  function pushToast(label: string, message: string, tone: ToastNotice['tone'] = 'warn', showEvents = true) {
    const id = `toast-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
    // A repeat of the same notice replaces it and restarts its countdown.
    setToasts(prev => [{ id, label, message, tone, showEvents }, ...prev.filter(t => t.label !== label || t.message !== message)].slice(0, 5));
    // Error pop-ups leave when their countdown bar ends, so hovering can pause them.
    if (tone === 'error') return;
    window.setTimeout(() => {
      setToasts(prev => prev.filter(t => t.id !== id));
    }, 9000);
  }

  function dismissToast(id: string) {
    setToasts(prev => prev.filter(t => t.id !== id));
  }
  const activeScansRef = useRef(0);
  const activeAreaScansRef = useRef<Array<{ id: string; queryKey: string; label: string; lat: number; lon: number }>>([]);

  function distanceMiles(lat1: number, lon1: number, lat2: number, lon2: number): number {
    const toRad = (deg: number) => (deg * Math.PI) / 180;
    const dLat = toRad(lat2 - lat1);
    const dLon = toRad(lon2 - lon1);
    const a =
      Math.sin(dLat / 2) * Math.sin(dLat / 2) +
      Math.cos(toRad(lat1)) * Math.cos(toRad(lat2)) * Math.sin(dLon / 2) * Math.sin(dLon / 2);
    return 3958.8 * 2 * Math.atan2(Math.sqrt(a), Math.sqrt(1 - a));
  }

  function findOverlappingActiveScan(queryKey: string, lat?: number, lon?: number): string | null {
    const norm = queryKey.trim().toLowerCase();
    for (const active of activeAreaScansRef.current) {
      if (norm && active.queryKey && active.queryKey === norm) {
        return `Already scanning "${active.label}" — wait for it to finish.`;
      }
      if (typeof lat === 'number' && typeof lon === 'number') {
        const miles = distanceMiles(lat, lon, active.lat, active.lon);
        if (miles < 10) {
          return `Skipped: within 10 mi of active scan "${active.label}" (${miles.toFixed(1)} mi away).`;
        }
      }
    }
    return null;
  }

  function newRunGroup(label: string): { id: string; label: string } {
    const asciiLabel = label.replace(/[^\x20-\x7E]/g, '-');
    const grp = { id: `grp-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`, label: asciiLabel };
    activeRunGroupRef.current = grp;
    return grp;
  }

  function groupHeaders(grp?: { id: string; label: string } | null): Record<string, string> {
    const g = grp ?? activeRunGroupRef.current;
    if (!g) return {};
    return { 'X-Run-Group': g.id, 'X-Run-Label': g.label };
  }
  const [scanningOSM, setScanningOSM] = useState(false);
  const [crawlingBatch, setCrawlingBatch] = useState(false);
  const [osmError, setOsmError] = useState('');
  const [osmLeads, setOsmLeads] = useState<LocalBusinessLead[]>([]);
  const [bgTask, setBgTask] = useState<BgTask | null>(null);
  const [pendingSourceURL, setPendingSourceURL] = useState('');
  const [findOpened, setFindOpened] = useState(false);
  // Whether the server can search for places, which needs a Geoapify key.
  const [locationSearch, setLocationSearch] = useState(false);
  useEffect(() => {
    fetch('/api/health')
      .then(r => (r.ok ? r.json() : Promise.reject()))
      .then((health: { location_search?: boolean }) => setLocationSearch(Boolean(health.location_search)))
      .catch(() => setLocationSearch(false));
  }, []);

  useEffect(() => {
    const onServerError = (e: Event) => {
      const { label, message } = (e as CustomEvent<ServerErrorDetail>).detail;
      pushToast(label, message, 'error', false);
    };
    window.addEventListener(SERVER_ERROR_EVENT, onServerError);
    return () => window.removeEventListener(SERVER_ERROR_EVENT, onServerError);
  }, []);
  useServerErrorPopup('Deals', loadError);
  useServerErrorPopup('Itinerary', routeError);

  // Load target metros once.
  useEffect(() => {
    const controller = new AbortController();
    fetch(API.metros, { signal: controller.signal })
      .then(r => (r.ok ? r.json() : Promise.reject()))
      .then((data: { metros?: Metro[] }) => {
        if (Array.isArray(data.metros)) setMetros(data.metros);
      })
      .catch(() => {});
    return () => controller.abort();
  }, []);

  useEffect(() => {
    if (appMode === 'find') setFindOpened(true);
  }, [appMode]);

  // Load registered deals from Postgres whenever metro or refreshTick changes.
  useEffect(() => {
    const controller = new AbortController();
    const qs = selectedMetro ? `?metro=${encodeURIComponent(selectedMetro)}` : '';
    setLoading(true);
    setLoadError('');

    fetch(`${API.deals}${qs}`, { signal: controller.signal })
      .then(r => (r.ok ? r.json() : Promise.reject()))
      .then((dealsRes: { deals?: NavigatorDeal[] }) => {
        setDeals(Array.isArray(dealsRes.deals) ? dealsRes.deals : []);
      })
      .catch(() => {
        if (!controller.signal.aborted) setLoadError('Could not load registered deals from Postgres.');
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });

    return () => controller.abort();
  }, [selectedMetro, refreshTick]);

  function togglePreferredCategory(cat: Category) {
    setPreferredCategories(prev => {
      const exists = prev.includes(cat);
      if (exists && prev.length === 1) return prev; // keep at least one active
      const next = exists ? prev.filter(c => c !== cat) : [...prev, cat];
      try {
        window.localStorage.setItem(PREFS_STORAGE_KEY, JSON.stringify(next));
      } catch {
        // ignore storage errors
      }
      return next;
    });
  }

  const visibleDeals = useMemo(() => {
    return deals.filter(d => {
      if (!preferredCategories.includes(d.category)) return false;
      if (category !== 'all' && d.category !== category) return false;
      if (statusFilter !== 'all' && d.status !== statusFilter) return false;
      if (searchArea && d.coords && (d.coords.lat !== 0 || d.coords.lon !== 0)) {
        if (searchArea.distanceTo(L.latLng(d.coords.lat, d.coords.lon)) > RADIUS_METERS) {
          return false;
        }
      }
      return true;
    });
  }, [deals, preferredCategories, category, statusFilter, searchArea]);

  type GroupedDeal = {
    primary: NavigatorDeal;
    locations: NavigatorDeal[];
  };

  // Group sidebar deals by listing_id so national brands never repeat per storefront,
  // and keep national brands visible even when clicking an area without a local pin yet.
  const groupedDeals = useMemo<GroupedDeal[]>(() => {
    const groups = new Map<string, GroupedDeal>();
    const hasCoords = (d: NavigatorDeal) => Boolean(d.coords && (d.coords.lat !== 0 || d.coords.lon !== 0));
    const inArea = (d: NavigatorDeal) =>
      !searchArea || !hasCoords(d) || searchArea.distanceTo(L.latLng(d.coords.lat, d.coords.lon)) <= RADIUS_METERS;

    for (const d of deals) {
      if (!preferredCategories.includes(d.category)) continue;
      if (category !== 'all' && d.category !== category) continue;
      if (statusFilter !== 'all' && d.status !== statusFilter) continue;
      const matchesArea = inArea(d);
      if (!matchesArea && d.scope !== 'national_franchise') continue;

      let group = groups.get(d.listing_id);
      if (!group) {
        group = { primary: d, locations: [] };
        groups.set(d.listing_id, group);
      }
      if (matchesArea && hasCoords(d)) {
        group.locations.push(d);
      }
    }
    return Array.from(groups.values());
  }, [deals, preferredCategories, category, statusFilter, searchArea]);

  // Initialize Leaflet map when in Plan & Navigate mode.
  useLayoutEffect(() => {
    if (appMode !== 'plan' || !mapElement.current || mapRef.current) return;
    const instance = L.map(mapElement.current, { center: DEFAULT_CENTER, zoom: 10, zoomControl: false });
    L.control.zoom({ position: 'bottomright' }).addTo(instance);
    L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', {
      maxZoom: 19,
      attribution: '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors',
    }).addTo(instance);
    areaLayer.current = L.layerGroup().addTo(instance);
    osmLayer.current = L.layerGroup().addTo(instance);
    dealsLayer.current = L.layerGroup().addTo(instance);
    routeLayer.current = L.layerGroup().addTo(instance);
    instance.on('click', (event: L.LeafletMouseEvent) => {
      setSearchArea(event.latlng.wrap());
    });
    instance.on('zoomend', () => {
      setMapZoom(instance.getZoom());
    });
    setMapZoom(instance.getZoom());
    mapRef.current = instance;

    return () => {
      instance.remove();
      mapRef.current = null;
      areaLayer.current = null;
      osmLayer.current = null;
      dealsLayer.current = null;
      routeLayer.current = null;
      markers.current.clear();
    };
  }, [appMode]);

  // Draw 20-mile click-search circle when searchArea is set.
  useEffect(() => {
    const layer = areaLayer.current;
    if (!layer) return;
    layer.clearLayers();
    if (!searchArea) return;
    L.circle(searchArea, {
      radius: RADIUS_METERS,
      color: '#076854',
      weight: 2,
      fillColor: '#076854',
      fillOpacity: 0.08,
    }).addTo(layer);
    L.circleMarker(searchArea, {
      radius: 5,
      color: '#076854',
      fillColor: '#ffffff',
      fillOpacity: 1,
      weight: 2,
    }).addTo(layer);
  }, [searchArea, appMode]);

  // While a trip is built, pulse the area it searches. The click-search circle is a different
  // size, so it is hidden until the trip is done.
  useEffect(() => {
    const map = mapRef.current;
    const start = lastTripRef.current?.start;
    if (!planningRoute || !map || !start) return;
    const center = L.latLng(start.lat, start.lon);
    const area = areaLayer.current;
    area?.remove();
    const ring = L.layerGroup([
      L.svgOverlay(radarSweep(), center.toBounds(TRIP_SEARCH_METERS * 2), { interactive: false, className: 'trip-sweep-overlay' }),
      L.circle(center, { radius: TRIP_SEARCH_METERS, color: '#249e82', weight: 2, fillColor: '#8fe3cd', fillOpacity: 0.07, className: 'trip-pulse', interactive: false }),
      L.circleMarker(center, { radius: 6, color: '#3fbf9f', fillColor: '#ffffff', fillOpacity: 1, weight: 3, interactive: false }),
    ]).addTo(map);
    map.flyToBounds(center.toBounds(TRIP_SEARCH_METERS * 2), { paddingTopLeft: [20, 110], paddingBottomRight: [20, 20], duration: 0.6 });
    return () => {
      ring.remove();
      // The map may have been torn down by leaving this screen.
      if (area && mapRef.current === map) area.addTo(map);
    };
  }, [planningRoute, appMode]);

  // Re-center map when switching metros.
  useEffect(() => {
    const map = mapRef.current;
    if (!map) return;
    const metro = metros.find(m => m.id === selectedMetro);
    if (metro) {
      map.setView([metro.coords.lat, metro.coords.lon], 11);
    }
  }, [selectedMetro, metros]);

  // Fit map bounds once when deals load in "All metros" view without an active area filter.
  useEffect(() => {
    const map = mapRef.current;
    if (!map || selectedMetro || searchArea) return;
    const points: L.LatLngExpression[] = [];
    for (const deal of visibleDeals) {
      if (deal.coords && (deal.coords.lat !== 0 || deal.coords.lon !== 0)) {
        points.push([deal.coords.lat, deal.coords.lon]);
      }
    }
    if (points.length > 0) {
      map.fitBounds(L.latLngBounds(points), { padding: [40, 40], maxZoom: 12 });
    }
  }, [visibleDeals, selectedMetro, searchArea, appMode]);

  // Render numbered area clusters when zoomed out (zoom < 10), or individual deal pins when zoomed in.
  useEffect(() => {
    const layer = dealsLayer.current;
    const map = mapRef.current;
    if (!layer || !map) return;
    layer.clearLayers();
    markers.current.clear();

    const pinnedDeals = visibleDeals.filter(d => d.coords && (d.coords.lat !== 0 || d.coords.lon !== 0));

    if (mapZoom < 10) {
      type Cluster = { label: string; deals: NavigatorDeal[]; latSum: number; lonSum: number };
      const clusters = new Map<string, Cluster>();
      for (const deal of pinnedDeals) {
        const key = deal.metro || `${Math.round(deal.coords.lat * 2)}:${Math.round(deal.coords.lon * 2)}`;
        const existing = clusters.get(key);
        if (existing) {
          existing.deals.push(deal);
          existing.latSum += deal.coords.lat;
          existing.lonSum += deal.coords.lon;
        } else {
          clusters.set(key, {
            label: deal.city ? `${deal.city}, ${deal.state}` : deal.metro || 'Area',
            deals: [deal],
            latSum: deal.coords.lat,
            lonSum: deal.coords.lon,
          });
        }
      }

      for (const cluster of clusters.values()) {
        const center: L.LatLngTuple = [
          cluster.latSum / cluster.deals.length,
          cluster.lonSum / cluster.deals.length,
        ];
        const icon = L.divIcon({
          className: 'map-pin-wrapper',
          html: `<span class="deal-cluster">${cluster.deals.length}</span>`,
          iconSize: [34, 34],
          iconAnchor: [17, 17],
        });
        const marker = L.marker(center, { icon })
          .bindTooltip(`${cluster.label} · ${cluster.deals.length} deal${cluster.deals.length === 1 ? '' : 's'} (click to zoom)`, {
            direction: 'top',
            offset: [0, -14],
          })
          .on('click', () => {
            const pts: L.LatLngExpression[] = cluster.deals.map(d => [d.coords.lat, d.coords.lon]);
            if (pts.length > 1) {
              map.flyToBounds(L.latLngBounds(pts), { padding: [60, 60], maxZoom: 12, duration: 0.45 });
            } else {
              map.flyTo(center, 12, { duration: 0.45 });
            }
          });
        marker.addTo(layer);
      }
      return;
    }

    for (const deal of pinnedDeals) {
      const key = `${deal.listing_id}:${deal.location_id}`;
      const icon = L.divIcon({
        className: 'map-pin-wrapper',
        html: `<span class="deal-pin deal-pin--${deal.status}"></span>`,
        iconSize: [24, 24],
        iconAnchor: [12, 12],
      });
      const marker = L.marker([deal.coords.lat, deal.coords.lon], { icon })
        .bindPopup(() => dealPopup(deal), { minWidth: 260, maxWidth: 280 })
        .on('click', () => setSelectedDealID(key));
      marker.addTo(layer);
      markers.current.set(key, marker);
    }

    if (pendingPopupKey.current) {
      const targetMarker = markers.current.get(pendingPopupKey.current);
      if (targetMarker) {
        targetMarker.openPopup();
        pendingPopupKey.current = null;
      }
    }
  }, [visibleDeals, mapZoom, appMode]);

  // Render OSM local business lead dots on the map — upgrading any branch that matches
  // a promoted deal (including national franchises) into a real clickable Deal Pin,
  // while respecting the Category and "Has deals only" map filters.
  useEffect(() => {
    const layer = osmLayer.current;
    if (!layer) return;
    layer.clearLayers();
    osmMarkers.current.clear();
    for (const lead of osmLeads) {
      if (!lead.coords || (lead.coords.lat === 0 && lead.coords.lon === 0)) continue;
      const leadCat = lead.category as Category;
      if (!preferredCategories.includes(leadCat)) continue;
      if (category !== 'all' && leadCat !== category) continue;

      const matched = matchDealForLead(lead.name, deals);
      const hasDeal = Boolean(matched) || lead.crawlState === 'deal';
      if (hasDealsOnly && !hasDeal) continue;

      const key = `${lead.name}-${lead.coords.lat}-${lead.coords.lon}`;
      if (matched) {
        const pinned: NavigatorDeal = {
          ...matched,
          business_name: lead.name || matched.business_name,
          address: lead.address || matched.address,
          phone: lead.phone || matched.phone,
          website_url: lead.website_url || matched.website_url,
          socials: (lead.socials?.x || lead.socials?.instagram || lead.socials?.facebook) ? lead.socials : matched.socials,
          coords: lead.coords,
        };
        const icon = L.divIcon({
          className: 'map-pin-wrapper',
          html: `<span class="deal-pin deal-pin--${matched.status}"></span>`,
          iconSize: [24, 24],
          iconAnchor: [12, 12],
        });
        const m = L.marker([lead.coords.lat, lead.coords.lon], { icon, zIndexOffset: 300 })
          .bindPopup(() => dealPopup(pinned), { minWidth: 260, maxWidth: 280 })
          .addTo(layer);
        osmMarkers.current.set(key, m);
        continue;
      }
      const stateClass = lead.crawlState ?? 'idle';
      const icon = L.divIcon({
        className: 'map-pin-wrapper',
        html: `<span class="osm-dot osm-dot--${stateClass}"></span>`,
        iconSize: [14, 14],
        iconAnchor: [7, 7],
      });
      const m = L.marker([lead.coords.lat, lead.coords.lon], { icon })
        .bindPopup(() => leadPopup(lead), { minWidth: 250, maxWidth: 280 })
        .addTo(layer);
      osmMarkers.current.set(key, m);
    }
  }, [osmLeads, deals, category, preferredCategories, hasDealsOnly, appMode]);

  function focusOsmLead(lead: LocalBusinessLead) {
    const map = mapRef.current;
    if (!map || !lead.coords) return;
    const key = `${lead.name}-${lead.coords.lat}-${lead.coords.lon}`;
    map.flyTo([lead.coords.lat, lead.coords.lon], Math.max(map.getZoom(), 15), { duration: 0.45 });
    const marker = osmMarkers.current.get(key);
    if (marker) {
      window.setTimeout(() => marker.openPopup(), 460);
    }
  }

  // Draw route polyline when an AI itinerary is active.
  useEffect(() => {
    const layer = routeLayer.current;
    if (!layer) return;
    layer.clearLayers();
    routeMarkers.current.clear();
    if (!itinerary) return;
    const stops = (itinerary.stops ?? []).filter(s => s.coords.lat !== 0 || s.coords.lon !== 0);
    if (stops.length === 0) return;
    const points: L.LatLngTuple[] = stops.map(s => [s.coords.lat, s.coords.lon]);
    if (itinerary.start) {
      const start: L.LatLngTuple = [itinerary.start.lat, itinerary.start.lon];
      points.unshift(start);
      L.marker(start, { icon: routeIcon('S', 'route-pin route-pin--start'), zIndexOffset: 900 }).bindPopup('Trip start').addTo(layer);
    }
    // Dashed because these are straight lines between stops, not roads.
    L.polyline(points, { color: '#076854', weight: 3, dashArray: '6 6' }).addTo(layer);
    for (const stop of stops) {
      const marker = L.marker([stop.coords.lat, stop.coords.lon], { icon: routeIcon(String(stop.order), 'route-pin'), zIndexOffset: 1000 })
        .bindPopup(() => stopPopup(stop), { maxWidth: 280 })
        .addTo(layer);
      routeMarkers.current.set(stop.order, marker);
    }
    // The extra bottom and left padding keeps stops clear of the floating controls.
    mapRef.current?.fitBounds(L.latLngBounds(points), { paddingTopLeft: [60, 130], paddingBottomRight: [60, 40], maxZoom: 14 });
  }, [itinerary, appMode]);

  function focusStop(stop: ItineraryStop) {
    const map = mapRef.current;
    const marker = routeMarkers.current.get(stop.order);
    if (!map || !marker) return;
    map.flyTo(marker.getLatLng(), Math.max(map.getZoom(), 15), { duration: 0.45 });
    window.setTimeout(() => marker.openPopup(), 460);
  }

  function focusDeal(deal: NavigatorDeal) {
    const key = `${deal.listing_id}:${deal.location_id}`;
    setSelectedDealID(key);
    const map = mapRef.current;
    if (!deal.coords || (deal.coords.lat === 0 && deal.coords.lon === 0)) {
      setSelectedChainDeal(deal);
      return;
    }
    setSelectedChainDeal(null);
    if (!map) return;
    const target: L.LatLngTuple = [deal.coords.lat, deal.coords.lon];
    if (map.getZoom() < 10) {
      pendingPopupKey.current = key;
      map.flyTo(target, 12, { duration: 0.45 });
      return;
    }
    const marker = markers.current.get(key);
    if (marker) {
      map.panTo(marker.getLatLng());
      marker.openPopup();
    }
  }

  function openPlanner() {
    setPlanConditions(prev => prev ?? {
      metro: selectedMetro,
      categories: category === 'all' ? preferredCategories : [category],
      maxStops: 5,
      heldIDs: [],
      includeUnverified: false,
      startTime: '09:00',
      reportFocus: 'checks',
    });
    setPlanOpen(true);
  }

  function tripStart(conditions: PlanConditions): TripStart | undefined {
    const metro = metros.find(m => m.id === conditions.metro);
    if (metro) return { lat: metro.coords.lat, lon: metro.coords.lon };
    const center = searchArea ?? mapRef.current?.getCenter();
    return center ? { lat: center.lat, lon: center.lng } : undefined;
  }

  async function generateItinerary(conditions: PlanConditions, start: TripStart | undefined = tripStart(conditions)) {
    lastTripRef.current = { conditions, start };
    setPlanOpen(false);
    setItinerary(null);
    setTripSteps([]);
    setPlanningRoute(true);
    setRouteError('');
    setSidebarView('itinerary');
    try {
      const response = await fetch(API.itinerary, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
        body: JSON.stringify({
          metro: conditions.metro,
          max_stops: conditions.maxStops,
          categories: conditions.categories,
          held_ids: conditions.heldIDs,
          include_unverified: conditions.includeUnverified,
          start_minute: minuteOfDay(conditions.startTime),
          report_focus: conditions.reportFocus,
          start,
        }),
      });
      if (!response.ok) {
        const problem: { error?: string } = await response.json().catch(() => ({}));
        setRouteError(problem.error || 'Could not generate itinerary.');
        return;
      }
      if (!response.body) {
        setRouteError('Could not generate itinerary.');
        return;
      }
      let finished = false;
      await readEventStream(response.body, (name, data) => {
        if (name === 'step') {
          const next = data as TripStep;
          // A later report for the same step replaces the earlier one, in place.
          setTripSteps(prev => (prev.some(s => s.key === next.key) ? prev.map(s => (s.key === next.key ? next : s)) : [...prev, next]));
        } else if (name === 'result') {
          finished = true;
          setItinerary(data as Itinerary);
        } else if (name === 'error') {
          finished = true;
          setRouteError((data as { error?: string }).error || 'Could not generate itinerary.');
        }
      });
      if (!finished) setRouteError('The connection ended before the trip was ready.');
    } catch {
      setRouteError('Network error generating itinerary.');
    } finally {
      setPlanningRoute(false);
    }
  }

  async function discoverAreaSources() {
    const center = searchArea ?? mapRef.current?.getCenter();
    if (!center || discovering) return;
    const startedAt = Date.now();
    setDiscovering(true);
    setDiscoverError('');
    setBgTask({
      kind: 'web',
      state: 'running',
      label: `Web search near ${center.lat.toFixed(2)}, ${center.lng.toFixed(2)}`,
      startedAt,
    });
    try {
      const response = await fetch(API.discoverSources, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ lat: center.lat, lon: center.lng }),
      });
      if (!response.ok) {
        const problem: { error?: string } = await response.json().catch(() => ({}));
        const msg = problem.error || 'Could not discover sources for this area.';
        pushToast('Web discovery', msg, 'error', true);
        setBgTask({ kind: 'web', state: 'error', label: 'Web search failed', startedAt, error: msg });
        return;
      }
      const data: DiscoverSourcesResponse = await response.json();
      setDiscovered(data);
      setBgTask({
        kind: 'web',
        state: 'done',
        label: data.area_label || 'Web sources',
        startedAt,
        elapsedSec: Math.max(1, Math.round((Date.now() - startedAt) / 1000)),
        count: data.sources.length,
      });
    } catch {
      const msg = 'Network error discovering sources.';
      pushToast('Web discovery', msg, 'error', true);
      setBgTask({ kind: 'web', state: 'error', label: 'Web search failed', startedAt, error: msg });
    } finally {
      setDiscovering(false);
    }
  }

  // Searching only moves the map. Scanning for local shops is a separate button, because it
  // depends on public servers that are often slow or unavailable.
  function showArea(center: L.LatLng) {
    setSearchArea(center);
    mapRef.current?.flyTo(center, 12, { duration: 0.6 });
    setSidebarView('deals');
  }

  async function searchAreaByQuery(e: React.FormEvent) {
    e.preventDefault();
    const q = areaQuery.trim();
    if (!q) {
      const metro = metros.find(m => m.id === selectedMetro);
      if (metro) showArea(L.latLng(metro.coords.lat, metro.coords.lon));
      else if (searchArea) showArea(searchArea);
      return;
    }
    setGeocoding(true);
    setOsmError('');
    try {
      const res = await fetch(`${API.geocode}?q=${encodeURIComponent(q)}`, {
        headers: groupHeaders(newRunGroup(`Place search - "${q}"`)),
      });
      if (!res.ok) {
        const problem: { error?: string } = await res.json().catch(() => ({}));
        pushToast('Geocode', problem.error || `Could not find "${q}".`, 'error', true);
        return;
      }
      const data: { display_name: string; coords: { lat: number; lon: number } } = await res.json();
      setSelectedMetro('');
      showArea(L.latLng(data.coords.lat, data.coords.lon));
    } catch {
      pushToast('Geocode', 'Network error searching location.', 'error', true);
    } finally {
      setGeocoding(false);
    }
  }

  async function enrichLeadSocials(leadsToCheck: LocalBusinessLead[], grp?: { id: string; label: string }) {
    const urls = leadsToCheck
      .filter(l => l.website_url && !l.socials?.x && !l.socials?.instagram && !l.socials?.facebook)
      .map(l => l.website_url!)
      .slice(0, 15);
    if (urls.length === 0) return;

    setEnrichingSocials(true);
    try {
      const res = await fetch(API.enrichSocials, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...groupHeaders(grp) },
        body: JSON.stringify({ urls }),
      });
      if (!res.ok) return;
      const data: { socials?: Record<string, { x?: string; instagram?: string; facebook?: string }> } = await res.json();
      const found = data.socials ?? {};
      if (Object.keys(found).length === 0) return;
      setOsmLeads(prev => prev.map(item => {
        const extra = item.website_url ? found[item.website_url] : undefined;
        if (!extra) return item;
        return {
          ...item,
          socials: {
            x: item.socials?.x || extra.x,
            instagram: item.socials?.instagram || extra.instagram,
            facebook: item.socials?.facebook || extra.facebook,
          },
        };
      }));
    } catch {
      // Best-effort social enrichment; ignore transient failures.
    } finally {
      setEnrichingSocials(false);
    }
  }

  async function fetchServerEvents() {
    try {
      const res = await fetch(API.events);
      if (!res.ok) return;
      const data: { events?: ServerEvent[] } = await res.json();
      setServerEvents(data.events ?? []);
    } catch {
      // ignore transient poll failures
    }
  }

  useEffect(() => {
    void fetchServerEvents();
    const intervalMs = eventsOpen ? 2000 : 8000;
    const id = window.setInterval(() => {
      void fetchServerEvents();
    }, intervalMs);
    return () => window.clearInterval(id);
  }, [eventsOpen]);

  useEffect(() => {
    if (!eventsOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setEventsOpen(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [eventsOpen]);

  async function retryServerEvent(ev: ServerEvent) {
    const r = ev.retry;
    if (!r) return;
    const grp = ev.group_id ? { id: ev.group_id, label: ev.group_label || ev.label } : newRunGroup(`Retry · ${ev.label}`);
    setRetryingEventID(ev.id);
    try {
      if (r.kind === 'shop_scan' && typeof r.lat === 'number' && typeof r.lon === 'number') {
        const retryCat = r.category && r.category !== 'all' ? (r.category as Category) : undefined;
        await scanLocalShops(L.latLng(r.lat, r.lon), r.radius_meters || scanRadiusMeters, grp, retryCat);
      } else if (r.kind === 'geocode' && r.query) {
        setAreaQuery(r.query);
        const res = await fetch(`${API.geocode}?q=${encodeURIComponent(r.query)}`, { headers: groupHeaders(grp) });
        if (res.ok) {
          const data: { coords: { lat: number; lon: number } } = await res.json();
          const center = L.latLng(data.coords.lat, data.coords.lon);
          setSearchArea(center);
          mapRef.current?.flyTo(center, 12, { duration: 0.6 });
          await scanLocalShops(center, undefined, grp);
        }
      } else if (r.kind === 'socials' && Array.isArray(r.urls) && r.urls.length > 0) {
        const res = await fetch(API.enrichSocials, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', ...groupHeaders(grp) },
          body: JSON.stringify({ urls: r.urls }),
        });
        if (res.ok) {
          const data: { socials?: Record<string, { x?: string; instagram?: string; facebook?: string }> } = await res.json();
          const found = data.socials ?? {};
          setOsmLeads(prev => prev.map(item => {
            const extra = item.website_url ? found[item.website_url] : undefined;
            if (!extra) return item;
            return {
              ...item,
              socials: {
                x: item.socials?.x || extra.x,
                instagram: item.socials?.instagram || extra.instagram,
                facebook: item.socials?.facebook || extra.facebook,
              },
            };
          }));
        }
      } else if ((r.kind === 'source' || r.kind === 'x_scrape') && r.url) {
        await fetch('/api/source-documents', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', ...groupHeaders(grp) },
          body: JSON.stringify({ url: r.url }),
        });
      }
    } finally {
      setRetryingEventID(null);
      void fetchServerEvents();
    }
  }

  async function scanLocalShops(
    overrideCenter?: L.LatLng,
    overrideRadiusMeters?: number,
    runGroup?: { id: string; label: string },
    overrideCategory?: Category,
    queryName?: string,
  ) {
    const center = overrideCenter ?? searchArea ?? mapRef.current?.getCenter();
    if (!center) return;
    const labelForGuard = (queryName || runGroup?.label || `${center.lat.toFixed(2)}, ${center.lng.toFixed(2)}`).trim();
    if (!overrideCategory) {
      const conflict = findOverlappingActiveScan(queryName || '', center.lat, center.lng);
      if (conflict) {
        pushToast('Area scan', conflict, 'warn', false);
        return;
      }
    }
    const grp = runGroup ?? newRunGroup(`Map scan - ${center.lat.toFixed(2)}, ${center.lng.toFixed(2)}`);
    const scanEntry = {
      id: grp.id,
      queryKey: (queryName || '').trim().toLowerCase(),
      label: labelForGuard,
      lat: center.lat,
      lon: center.lng,
    };
    if (!overrideCategory) {
      activeAreaScansRef.current.push(scanEntry);
    }
    const startedAt = Date.now();
    const catsToScan: Category[] = overrideCategory
      ? [overrideCategory]
      : category === 'all'
        ? [...preferredCategories]
        : [category];
    const radius = overrideRadiusMeters ?? scanRadiusMeters;
    activeScansRef.current++;
    setScanningOSM(true);
    setOsmError('');
    if (!overrideCategory) {
      setOsmLeads([]);
    }
    setBgTask({
      kind: 'osm',
      state: 'running',
      label: `Finding ${catsToScan.length} categor${catsToScan.length === 1 ? 'y' : 'ies'} (${(radius / 1609.34).toFixed(0)} mi)…`,
      startedAt,
    });

    const seen = new Set<string>();
    let totalFound = 0;
    const errors: string[] = [];
    const allFresh: LocalBusinessLead[] = [];

    try {
      await Promise.all(catsToScan.map(async cat => {
        const catLabel = CATEGORY_LABELS[cat];
        try {
          const response = await fetch(API.scanArea, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', ...groupHeaders(grp) },
            body: JSON.stringify({
              lat: center.lat,
              lon: center.lng,
              radius_meters: radius,
              category: cat,
              limit: 40,
            }),
          });
          if (!response.ok) {
            const problem: { error?: string } = await response.json().catch(() => ({}));
            errors.push(`${catLabel}: ${problem.error || 'Shop scan failed'}`);
            return;
          }
          const data: ScanAreaResponse = await response.json();
          const fresh: LocalBusinessLead[] = [];
          for (const biz of data.businesses ?? []) {
            const key = `${biz.name.toLowerCase()}|${biz.website_url || biz.socials?.x || ''}`;
            if (seen.has(key)) continue;
            seen.add(key);
            fresh.push({ ...biz, crawlState: biz.already_registered ? 'irrelevant' : 'idle' });
          }
          if (fresh.length > 0) {
            totalFound += fresh.length;
            allFresh.push(...fresh);
            setOsmLeads(prev => {
              const existing = new Set(prev.map(p => `${p.name.toLowerCase()}|${p.website_url || p.socials?.x || ''}`));
              const merged = fresh.filter(f => !existing.has(`${f.name.toLowerCase()}|${f.website_url || f.socials?.x || ''}`));
              return merged.length > 0 ? [...prev, ...merged] : prev;
            });
          }
        } catch {
          errors.push(`${catLabel}: network error`);
        }
      }));

      if (errors.length > 0) {
        pushToast('Shop scan', errors.join(' · '), 'error', true);
      }
      setBgTask({
        kind: 'osm',
        state: totalFound > 0 || errors.length === 0 ? 'done' : 'error',
        label: `Mapped ${totalFound} shops (${catsToScan.length} cat${catsToScan.length === 1 ? '' : 's'})`,
        startedAt,
        elapsedSec: Math.max(1, Math.round((Date.now() - startedAt) / 1000)),
        count: totalFound,
        error: errors[0],
      });
      if (allFresh.length > 0) {
        void enrichLeadSocials(allFresh, grp);
      }
    } finally {
      if (!overrideCategory) {
        activeAreaScansRef.current = activeAreaScansRef.current.filter(a => a.id !== scanEntry.id);
      }
      activeScansRef.current = Math.max(0, activeScansRef.current - 1);
      setScanningOSM(activeScansRef.current > 0);
    }
  }

  const MAX_MAP_CONCURRENT = 4;

  function leadKeyOf(biz: LocalBusinessLead): string {
    return `${biz.name}-${biz.coords.lat}-${biz.coords.lon}`;
  }

  function updateCrawlBanner() {
    const active = activeCrawlsRef.current;
    const queued = crawlQueueRef.current.length;
    setActiveCrawlCount(active);
    setCrawlQueueCount(queued);
    setCrawlingBatch(active > 0 || queued > 0);
    if (active > 0 || queued > 0) {
      setBgTask({
        kind: 'osm',
        state: 'running',
        label: `Crawling ${active} active${queued > 0 ? ` · ${queued} queued` : ''} · ${crawlDealsRef.current} deal${crawlDealsRef.current === 1 ? '' : 's'}`,
        startedAt: crawlStartedAtRef.current || Date.now(),
      });
    } else if (crawlDoneRef.current > 0) {
      const elapsedSec = Math.max(1, Math.round((Date.now() - (crawlStartedAtRef.current || Date.now())) / 1000));
      setBgTask({
        kind: 'osm',
        state: 'done',
        label: `Crawled ${crawlDoneRef.current} target${crawlDoneRef.current === 1 ? '' : 's'} (${crawlDealsRef.current} with deals)`,
        startedAt: crawlStartedAtRef.current || Date.now(),
        elapsedSec,
        count: crawlDealsRef.current,
      });
    }
  }

  function drainCrawlQueue() {
    while (activeCrawlsRef.current < MAX_MAP_CONCURRENT && crawlQueueRef.current.length > 0) {
      const job = crawlQueueRef.current.shift()!;
      activeCrawlsRef.current++;
      updateCrawlBanner();

      setOsmLeads(prev => prev.map(item => (
        leadKeyOf(item) === job.leadKey
          ? { ...item, crawlState: 'crawling', crawlNote: `Checking ${job.url.includes('x.com/') ? 'X' : 'site'} (Jev → Claude)…` }
          : item
      )));

      void (async () => {
        try {
          const res = await fetch('/api/source-documents', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', ...groupHeaders() },
            body: JSON.stringify({ url: job.url }),
          });
          if (!res.ok) {
            setOsmLeads(prev => prev.map(item => (
              leadKeyOf(item) === job.leadKey
                ? { ...item, crawlState: 'error', crawlNote: `HTTP ${res.status}` }
                : item
            )));
            return;
          }
          const doc: { outcome?: string; candidates?: unknown[]; gate_kind?: string } = await res.json();
          const hasDeals = doc.outcome === 'candidates_produced' && Array.isArray(doc.candidates) && doc.candidates.length > 0;
          if (hasDeals) crawlDealsRef.current++;
          const note = hasDeals
            ? `${doc.candidates!.length} deal candidate${doc.candidates!.length === 1 ? '' : 's'} extracted`
            : doc.outcome === 'irrelevant'
              ? `Filtered by Jev (${doc.gate_kind || 'unrelated'})`
              : doc.outcome || 'Checked';
          setOsmLeads(prev => prev.map(item => (
            leadKeyOf(item) === job.leadKey
              ? {
                  ...item,
                  already_registered: true,
                  crawlState: hasDeals ? 'deal' : (item.crawlState === 'deal' ? 'deal' : 'irrelevant'),
                  crawlNote: note,
                }
              : item
          )));
        } catch {
          setOsmLeads(prev => prev.map(item => (
            leadKeyOf(item) === job.leadKey
              ? { ...item, crawlState: 'error', crawlNote: 'Network error' }
              : item
          )));
        } finally {
          activeCrawlsRef.current = Math.max(0, activeCrawlsRef.current - 1);
          crawlDoneRef.current++;
          queuedURLsRef.current.delete(job.url);
          updateCrawlBanner();
          drainCrawlQueue();
        }
      })();
    }
  }

  function enqueueLeadCrawl(lead: LocalBusinessLead, targetURL: string) {
    const clean = targetURL.trim();
    if (!clean || queuedURLsRef.current.has(clean)) return;
    if (activeCrawlsRef.current === 0 && crawlQueueRef.current.length === 0) {
      crawlStartedAtRef.current = Date.now();
      crawlDoneRef.current = 0;
      crawlDealsRef.current = 0;
    }
    const key = leadKeyOf(lead);
    queuedURLsRef.current.add(clean);
    crawlQueueRef.current.push({ leadKey: key, url: clean, name: lead.name });
    setOsmLeads(prev => prev.map(item => (
      leadKeyOf(item) === key && item.crawlState !== 'crawling' && item.crawlState !== 'deal'
        ? { ...item, crawlState: 'queued', crawlNote: 'Queued for Jev → Claude…' }
        : item
    )));
    updateCrawlBanner();
    drainCrawlQueue();
  }

  function crawlNextBatch(batchSize = 5) {
    const targets = osmLeads
      .filter(lead => !lead.already_registered && (lead.website_url || lead.socials?.x) && (!lead.crawlState || lead.crawlState === 'idle'))
      .slice(0, batchSize);
    for (const lead of targets) {
      const targetURL = lead.website_url || lead.socials?.x || '';
      if (targetURL) enqueueLeadCrawl(lead, targetURL);
    }
  }

  function queueAllXLeads() {
    for (const lead of osmLeads) {
      if (lead.socials?.x) {
        enqueueLeadCrawl(lead, lead.socials.x);
      }
    }
  }

  function openBgTaskResult() {
    setAppMode('plan');
    setSidebarView('deals');
  }

  function sendToPipeline(sourceURL: string) {
    setPendingSourceURL(sourceURL);
    setAppMode('find');
  }

  const runningEvents = serverEvents.filter(e => e.status === 'running');
  const runningLabels = runningEvents.length > 0
    ? runningEvents.map(e => e.label)
    : bgTask?.state === 'running' ? [bgTask.label] : [];

  const headerNavButtons = (
    <>
      <div className="mode-switch" role="group" aria-label="Workspace mode">
        <button
          type="button"
          aria-pressed={appMode === 'plan'}
          onClick={() => {
            setAppMode('plan');
            setRefreshTick(t => t + 1);
          }}
        >
          Plan &amp; Navigate
        </button>
        <button
          type="button"
          aria-pressed={appMode === 'find'}
          onClick={() => setAppMode('find')}
        >
          Find &amp; Add Deals
        </button>
      </div>
      <button
        type="button"
        className="prefs-btn"
        onClick={() => {
          setEventsOpen(true);
          void fetchServerEvents();
        }}
        title={runningLabels.length > 0
          ? `In progress:\n${runningLabels.join('\n')}`
          : 'Inspect server events history, staging progress, and retry failures'}
      >
        {runningLabels.length > 0 && <span className="search-spinner events-spinner" aria-hidden="true" />}
        Events
        {serverEvents.some(e => e.status === 'running')
          ? ` (${serverEvents.filter(e => e.status === 'running').length} active)`
          : serverEvents.some(e => e.status === 'error')
            ? ` (${serverEvents.filter(e => e.status === 'error').length} failed)`
            : serverEvents.length > 0
              ? ` (${serverEvents.length})`
              : ''}
      </button>
      <button
        type="button"
        className="prefs-btn"
        onClick={() => setPrefsOpen(true)}
        title="Choose which deal categories you want to track and scan"
        aria-label="Category preferences"
      >
        <span className="gear-icon" aria-hidden="true">⚙</span>{preferredCategories.length < ALL_CATEGORIES.length ? ` ${preferredCategories.length}/${ALL_CATEGORIES.length}` : ''}
      </button>
    </>
  );

  return (
    <main className={appMode === 'plan' ? 'main--fullbleed' : ''}>
      {appMode === 'find' && (
        <header className="intro intro-bar">
          <div className="intro-left">
            {headerNavButtons}
          </div>
        </header>
      )}

      {toasts.some(t => t.tone !== 'error') && (
        <div className="toast-stack" aria-live="polite" aria-label="Notifications">
          {toasts.filter(t => t.tone !== 'error').map(t => (
            <div key={t.id} className={`toast toast--${t.tone}`} role="status">
              <div className="toast-head">
                <span className="toast-label">{t.label}</span>
                <div className="toast-actions">
                  {t.showEvents && (
                    <button
                      type="button"
                      className="toast-link"
                      onClick={() => {
                        setEventsOpen(true);
                        void fetchServerEvents();
                        dismissToast(t.id);
                      }}
                    >
                      Events →
                    </button>
                  )}
                  <button type="button" className="toast-close" onClick={() => dismissToast(t.id)} aria-label="Dismiss notification">
                    ✕
                  </button>
                </div>
              </div>
              <p className="toast-msg">{t.message}</p>
            </div>
          ))}
        </div>
      )}

      <div className="error-popup-stack" aria-label="Server errors">
        {toasts.filter(t => t.tone === 'error').map(t => (
          <div key={t.id} className="toast toast--error error-popup" role="alert">
            <div className="toast-head">
              <span className="toast-label">{t.label}</span>
              <div className="toast-actions">
                {t.showEvents && (
                  <button
                    type="button"
                    className="toast-link"
                    onClick={() => {
                      setEventsOpen(true);
                      void fetchServerEvents();
                      dismissToast(t.id);
                    }}
                  >
                    Events →
                  </button>
                )}
                <button type="button" className="toast-close" onClick={() => dismissToast(t.id)} aria-label="Dismiss notification">
                  ✕
                </button>
              </div>
            </div>
            <p className="toast-msg">{t.message}</p>
            <div className="error-popup-timer" aria-hidden="true" onAnimationEnd={e => { e.stopPropagation(); dismissToast(t.id); }} />
          </div>
        ))}
      </div>

      {eventsOpen && (
        <div className="prefs-backdrop" role="dialog" aria-modal="true" aria-label="Server events and staging" onClick={() => setEventsOpen(false)}>
          <div className="prefs-modal events-modal" onClick={e => e.stopPropagation()}>
            <div className="prefs-head">
              <h2>Server Events &amp; Staging</h2>
              <div className="events-head-actions">
                <button type="button" onClick={() => void fetchServerEvents()}>Refresh</button>
                <button type="button" onClick={() => setEventsOpen(false)}>Close</button>
              </div>
            </div>
            <p className="prefs-sub">
              Polling live every 2s. Click <strong>Retry ↻</strong> on any failed event to restart just that step.
            </p>
            <div className="events-filters" role="group" aria-label="Filter server events">
              <button type="button" aria-pressed={eventsFilter === 'all'} onClick={() => setEventsFilter('all')}>
                All ({serverEvents.length})
              </button>
              <button type="button" aria-pressed={eventsFilter === 'running'} onClick={() => setEventsFilter('running')}>
                Running ({serverEvents.filter(e => e.status === 'running').length})
              </button>
              <button type="button" aria-pressed={eventsFilter === 'error'} onClick={() => setEventsFilter('error')}>
                Failed ({serverEvents.filter(e => e.status === 'error').length})
              </button>
            </div>
            <div className="events-list">
              {(() => {
                const filtered = serverEvents.filter(ev => eventsFilter === 'all' || ev.status === eventsFilter);
                const groupOrder: string[] = [];
                const groupMap = new Map<string, { id: string; label: string; items: ServerEvent[] }>();
                for (const ev of filtered) {
                  const gid = ev.group_id || ev.id;
                  let grp = groupMap.get(gid);
                  if (!grp) {
                    grp = { id: gid, label: ev.group_label || ev.label, items: [] };
                    groupMap.set(gid, grp);
                    groupOrder.push(gid);
                  }
                  grp.items.push(ev);
                }
                if (groupOrder.length === 0) {
                  return (
                    <p className="empty-results">
                      No server events yet. Run an area search, shop scan, or source check to see live stages here.
                    </p>
                  );
                }
                return groupOrder.map((gid, groupIdx) => {
                  const grp = groupMap.get(gid)!;
                  const steps = [...grp.items].reverse();
                  const grpStatus: ServerEvent['status'] = steps.some(s => s.status === 'running')
                    ? 'running'
                    : steps.some(s => s.status === 'error')
                      ? 'error'
                      : steps.some(s => s.status === 'warn')
                        ? 'warn'
                        : 'ok';
                  const latestAt = grp.items[0]?.updated_at;
                  const isGroupOpen = collapsedGroups[grp.id] !== undefined
                    ? !collapsedGroups[grp.id]
                    : (groupIdx === 0 || grpStatus === 'running' || grpStatus === 'error');
                  return (
                    <div key={grp.id} className={`event-group event-group--${grpStatus}`}>
                      <button
                        type="button"
                        className="event-group-summary"
                        aria-expanded={isGroupOpen}
                        onClick={() => setCollapsedGroups(prev => ({ ...prev, [grp.id]: isGroupOpen }))}
                      >
                        <span className="event-chevron">{isGroupOpen ? '▾' : '▸'}</span>
                        <span className="event-group-title">{grp.label}</span>
                        <span className="event-group-meta">
                          {steps.length} step{steps.length === 1 ? '' : 's'}
                          {latestAt ? ` · ${new Date(latestAt).toLocaleTimeString()}` : ''}
                        </span>
                        <span className={`event-status event-status--${grpStatus}`}>{grpStatus}</span>
                      </button>
                      {isGroupOpen && (
                        <div className="event-group-steps">
                          {steps.map(ev => {
                            const isStepOpen = expandedSteps[ev.id] !== undefined
                              ? expandedSteps[ev.id]
                              : (ev.status === 'running' || ev.status === 'error');
                            return (
                              <div key={ev.id} className={`event-step event-step--${ev.status}`}>
                                <button
                                  type="button"
                                  className="event-step-summary"
                                  aria-expanded={isStepOpen}
                                  onClick={() => setExpandedSteps(prev => ({ ...prev, [ev.id]: !isStepOpen }))}
                                >
                                  <span className="event-chevron">{isStepOpen ? '▾' : '▸'}</span>
                                  <span className="event-kind">{ev.kind.replace('_', ' ')}</span>
                                  <strong className="event-label">{ev.label}</strong>
                                  {ev.detail && <span className="event-step-brief">{ev.detail}</span>}
                                  <span className={`event-status event-status--${ev.status}`}>{ev.status}</span>
                                </button>
                                {isStepOpen && (
                                  <div className="event-step-body">
                                    {ev.stages && ev.stages.length > 0 && (
                                      <ol className="event-stages">
                                        {ev.stages.map((st, idx) => (
                                          <li key={`${ev.id}-${idx}`} className={`event-stage event-stage--${st.status}`}>
                                            <span className="event-stage-name">{st.stage}</span>
                                            {st.summary && <span className="event-stage-summary">{st.summary}</span>}
                                          </li>
                                        ))}
                                      </ol>
                                    )}
                                    <div className="event-card-foot">
                                      <span className="deal-submeta">{new Date(ev.updated_at).toLocaleTimeString()}</span>
                                      <div className="events-head-actions">
                                        {ev.retry?.kind === 'shop_scan' && typeof ev.retry.lat === 'number' && typeof ev.retry.lon === 'number' && (
                                          <button
                                            type="button"
                                            className="tui-link-btn"
                                            onClick={() => {
                                              const pt = L.latLng(ev.retry!.lat!, ev.retry!.lon!);
                                              setSearchArea(pt);
                                              setEventsOpen(false);
                                              mapRef.current?.flyTo(pt, 12, { duration: 0.5 });
                                            }}
                                          >
                                            Fly to area ⌖
                                          </button>
                                        )}
                                        {ev.retry && ev.status !== 'running' && (
                                          <button
                                            type="button"
                                            className="event-retry-btn"
                                            disabled={retryingEventID === ev.id}
                                            onClick={() => void retryServerEvent(ev)}
                                          >
                                            {retryingEventID === ev.id ? 'Restarting…' : 'Retry ↻'}
                                          </button>
                                        )}
                                      </div>
                                    </div>
                                  </div>
                                )}
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  );
                });
              })()}
            </div>
          </div>
        </div>
      )}

      {planOpen && planConditions && (
        <div className="prefs-backdrop" role="dialog" aria-modal="true" aria-label="Plan a trip" onClick={() => setPlanOpen(false)}>
          <form
            className="prefs-modal plan-modal"
            onClick={e => e.stopPropagation()}
            onSubmit={e => { e.preventDefault(); void generateItinerary(planConditions); }}
          >
            <div className="prefs-head">
              <h2>Plan a trip</h2>
              <button type="button" onClick={() => setPlanOpen(false)}>Cancel</button>
            </div>
            <label className="plan-field">
              <span>Where</span>
              <select value={planConditions.metro} onChange={e => setPlanConditions({ ...planConditions, metro: e.target.value })}>
                <option value="">Current map area (all metros)</option>
                {metros.map(m => <option key={m.id} value={m.id}>{m.name}, {m.state}</option>)}
              </select>
              <span className="plan-hint">
                Starts at the {planConditions.metro ? 'metro center' : searchArea ? 'searched place' : 'map center'}. Looks for branches within about 15 miles.
              </span>
            </label>
            <label className="plan-field">
              <span>Start time</span>
              <input type="time" required value={planConditions.startTime} onChange={e => setPlanConditions({ ...planConditions, startTime: e.target.value })} />
            </label>
            <p className="plan-hint">Stops are scheduled around offer time limits and OpenStreetMap hours where they can be read. Travel time is an estimate without traffic.</p>
            <fieldset className="plan-group">
              <legend>Categories</legend>
              {ALL_CATEGORIES.map(cat => (
                <label key={cat}>
                  <input type="checkbox" checked={planConditions.categories.includes(cat)} onChange={() => setPlanConditions({ ...planConditions, categories: toggled(planConditions.categories, cat) })} />
                  {CATEGORY_LABELS[cat]}
                </label>
              ))}
            </fieldset>
            <fieldset className="plan-group">
              <legend>Stops (up to)</legend>
              {[3, 5, 8].map(n => (
                <label key={n}>
                  <input type="radio" name="plan-stops" checked={planConditions.maxStops === n} onChange={() => setPlanConditions({ ...planConditions, maxStops: n })} />
                  {n}
                </label>
              ))}
            </fieldset>
            <fieldset className="plan-group">
              <legend>ID I have (optional)</legend>
              {(Object.keys(HELD_ID_LABELS) as HeldID[]).map(id => (
                <label key={id}>
                  <input type="checkbox" checked={planConditions.heldIDs.includes(id)} onChange={() => setPlanConditions({ ...planConditions, heldIDs: toggled(planConditions.heldIDs, id) })} />
                  {HELD_ID_LABELS[id]}
                </label>
              ))}
            </fieldset>
            <label className="plan-check">
              <input type="checkbox" checked={planConditions.includeUnverified} onChange={e => setPlanConditions({ ...planConditions, includeUnverified: e.target.checked })} />
              Include unverified offers
            </label>
            <label className="plan-field">
              <span>Report highlights should focus on</span>
              <select value={planConditions.reportFocus} onChange={e => setPlanConditions({ ...planConditions, reportFocus: e.target.value as ReportFocus })}>
                {(Object.keys(FOCUS_LABELS) as ReportFocus[]).map(f => <option key={f} value={f}>{FOCUS_LABELS[f]}</option>)}
              </select>
            </label>
            <button type="submit" className="map-chip-btn map-chip-btn--primary" disabled={planningRoute || planConditions.categories.length === 0}>
              Generate trip
            </button>
          </form>
        </div>
      )}

      {prefsOpen && (
        <div className="prefs-backdrop" role="dialog" aria-modal="true" aria-label="Category preferences" onClick={() => setPrefsOpen(false)}>
          <div className="prefs-modal" onClick={e => e.stopPropagation()}>
            <div className="prefs-head">
              <h2>Category Preferences</h2>
              <button type="button" onClick={() => setPrefsOpen(false)}>Done</button>
            </div>
            <p className="prefs-sub">
              Pick the categories you care about. These filter the map, Deals sidebar, AI route planner, and local area scans.
            </p>
            <div className="prefs-list">
              {ALL_CATEGORIES.map(cat => {
                const checked = preferredCategories.includes(cat);
                return (
                  <label key={cat} className={`prefs-item${checked ? ' prefs-item--checked' : ''}`}>
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={() => togglePreferredCategory(cat)}
                    />
                    <span className="prefs-item-text">
                      <strong>{CATEGORY_LABELS[cat]}</strong>
                      <span>{CATEGORY_DESCRIPTIONS[cat]}</span>
                    </span>
                  </label>
                );
              })}
            </div>
          </div>
        </div>
      )}

      {/* Once opened, this stays loaded and is only hidden, so running and queued checks
          carry on and their progress is there on return. */}
      {(appMode === 'find' || findOpened) && (
        <section className="explorer explorer--find" aria-label="Find and add deals" hidden={appMode !== 'find'}>
          <ErrorBoundary scope="SourceIntake workspace (source-intake.tsx)" onReset={() => setAppMode('plan')}>
            <SourceIntake
              embedded
              active={appMode === 'find'}
              initialURL={pendingSourceURL}
              onInitialURLUsed={() => setPendingSourceURL('')}
              // Only while shown, so Escape on the map does not act on this screen.
              onClose={appMode === 'find' ? () => {
                setAppMode('plan');
                setRefreshTick(t => t + 1);
              } : undefined}
            />
          </ErrorBoundary>
        </section>
      )}

      {appMode !== 'find' && (
        <section className="explorer explorer--fullbleed" aria-label="Deals explorer">
          <div className="explorer-body">
            <div className="plan-left">
              <div className="map-stage">
                <div className="map-floating-controls" role="region" aria-label="Map search and filters">
                  <div className="map-float-row">
                    <form className="area-search-form map-float-pill" onSubmit={e => void searchAreaByQuery(e)}>
                      <input
                        type="search"
                        value={areaQuery}
                        onChange={e => setAreaQuery(e.target.value)}
                        placeholder="Search city, ZIP, or place…"
                        aria-label="Search area"
                      />
                      <button type="submit" className="search-button" disabled={!areaQuery.trim() && !selectedMetro && !searchArea}>
                        {geocoding ? 'Locating…' : 'Search'}
                      </button>
                    </form>
                    <div className="map-float-pill map-float-nav">
                      {headerNavButtons}
                    </div>
                  </div>
                  <div className="map-float-row map-float-filters">
                    <label className="map-chip-select">
                      <select
                        aria-label="Metro"
                        value={selectedMetro}
                        onChange={e => {
                          setSelectedMetro(e.target.value);
                          setSearchArea(null);
                        }}
                      >
                        <option value="">All metros</option>
                        {metros.map(m => <option key={m.id} value={m.id}>{m.name}, {m.state}</option>)}
                      </select>
                    </label>
                    <label className="map-chip-select">
                      <select aria-label="Category" value={category} onChange={e => setCategory(e.target.value as Category | 'all')}>
                        <option value="all">All categories</option>
                        {Object.entries(CATEGORY_LABELS).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
                      </select>
                    </label>
                    <label className="map-chip-select">
                      <select aria-label="Radius" value={scanRadiusMeters} onChange={e => setScanRadiusMeters(Number(e.target.value))}>
                        <option value={5000}>3 mi</option>
                        <option value={8000}>5 mi</option>
                        <option value={14000}>9 mi</option>
                      </select>
                    </label>
                    <label className="map-chip-select">
                      <select aria-label="Status" value={statusFilter} onChange={e => setStatusFilter(e.target.value as ListingStatus | 'all')}>
                        <option value="all">All statuses</option>
                        {Object.entries(STATUS_LABELS).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
                      </select>
                    </label>
                    <label className="map-chip-toggle">
                      <input
                        type="checkbox"
                        checked={hasDealsOnly}
                        onChange={e => setHasDealsOnly(e.target.checked)}
                      />
                      <span>Has deals</span>
                    </label>
                    <button type="button" className="map-chip-btn map-chip-btn--primary" onClick={openPlanner} disabled={planningRoute}>
                      {planningRoute ? 'Planning…' : 'Plan route (AI)'}
                    </button>
                    {searchArea && (
                      <>
                        <button type="button" className="map-chip-btn" onClick={() => void discoverAreaSources()} disabled={discovering}>
                          {discovering ? 'Searching web…' : 'Web sources'}
                        </button>
                        <button
                          type="button"
                          className="map-chip-btn"
                          onClick={() => void scanLocalShops()}
                          disabled={scanningOSM || !locationSearch}
                          title={locationSearch
                            ? 'Finds nearby businesses with a website, to check for offers. Search by Geoapify, data © OpenStreetMap contributors. A listed business may not have an offer.'
                            : 'Needs a Geoapify key (GEOAPIFY_KEY). You can still paste a business website into Find & Add Deals.'}
                        >
                          {scanningOSM ? 'Scanning shops…' : locationSearch ? 'Scan local shops' : 'Scan local shops (needs Geoapify key)'}
                        </button>
                        <button type="button" className="map-chip-btn" onClick={() => { setSearchArea(null); setDiscovered(null); setOsmLeads([]); }}>
                          Clear area ✕
                        </button>
                      </>
                    )}
                  </div>
                  {loadError && <p className="map-float-error" role="alert">{loadError}</p>}
                </div>
                <div ref={mapElement} className="map" role="region" aria-label="Registered Veterans Day deals map" />
              {selectedChainDeal && (
                <div className="chain-deal-popup" role="dialog" aria-label={`${selectedChainDeal.business_name} details`}>
                  <div className="chain-deal-popup-head">
                    <strong>{selectedChainDeal.business_name}</strong>
                    <button type="button" className="chain-deal-close" onClick={() => setSelectedChainDeal(null)} aria-label="Close popup">✕</button>
                  </div>
                  <div className="popup-meta">
                    {STATUS_LABELS[selectedChainDeal.status]} · {CATEGORY_LABELS[selectedChainDeal.category]}
                    {selectedChainDeal.human_verified ? ' · Human ✓' : ''}
                    {selectedChainDeal.ai_verified ? ' · AI ✓' : ''}
                  </div>
                  <p className="popup-summary">{selectedChainDeal.offer_summary}</p>
                  <dl className="popup-details">
                    <dt>Scope</dt>
                    <dd>National brand · participating locations nationwide</dd>
                    <dt>Hours</dt>
                    <dd>{selectedChainDeal.hours_note || selectedChainDeal.time_window.replace(/_/g, ' ')}</dd>
                    <dt>ID Proof</dt>
                    <dd>{selectedChainDeal.id_required.replace(/_/g, ' ')}</dd>
                    {selectedChainDeal.evidence_url && (
                      <>
                        <dt>Source</dt>
                        <dd>
                          <a href={selectedChainDeal.evidence_url} target="_blank" rel="noopener noreferrer" className="popup-source-link">
                            {selectedChainDeal.source_name || 'Verified source'} ↗
                          </a>
                        </dd>
                      </>
                    )}
                  </dl>
                  <a
                    href={`https://www.google.com/maps/search/?api=1&query=${encodeURIComponent(selectedChainDeal.business_name)}`}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="popup-nav-btn"
                  >
                    Find nearest in Google Maps ↗
                  </a>
                </div>
              )}
              </div>

            </div>
            <aside className="results" aria-label="Deals sidebar">
              <div className="sidebar-views" role="group" aria-label="Sidebar view">
                <button type="button" aria-pressed={sidebarView === 'deals'} onClick={() => setSidebarView('deals')}>
                  Deals ({groupedDeals.length})
                </button>
                <button type="button" aria-pressed={sidebarView === 'itinerary'} onClick={() => setSidebarView('itinerary')}>
                  Itinerary
                </button>
              </div>

              {sidebarView === 'deals' && (
                <section className="results-content" aria-label="Registered deals">
                  {discovering && <p className="empty-results">Searching the web for Veterans Day sources in this area…</p>}
                  {scanningOSM && <p className="empty-results">Searching for local businesses with a website or social page…</p>}
                  {osmLeads.length > 0 && (
                    <div className="discovered-box" aria-label="Local businesses to check">
                      <div className="discovered-head">
                        <strong>Businesses to check · {osmLeads.length} · Geoapify, © OpenStreetMap contributors</strong>
                        <button type="button" className="tui-link-btn" onClick={() => setOsmLeads([])}>Clear</button>
                      </div>
                      <div className="discovered-actions">
                        <button
                          type="button"
                          className="search-button"
                          disabled={scanningOSM || osmLeads.every(l => l.already_registered || !(l.website_url || l.socials?.x) || (l.crawlState && l.crawlState !== 'idle'))}
                          onClick={() => crawlNextBatch(5)}
                        >
                          {crawlingBatch ? `Queue +5 (${activeCrawlCount} active · ${crawlQueueCount} queued)` : 'Queue next 5 (4 parallel)'}
                        </button>
                        {osmLeads.some(l => l.socials?.x) && (
                          <button
                            type="button"
                            disabled={scanningOSM}
                            onClick={() => queueAllXLeads()}
                          >
                            Queue all X ({osmLeads.filter(l => l.socials?.x).length})
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={enrichingSocials || scanningOSM || osmLeads.every(l => !l.website_url || Boolean(l.socials?.x || l.socials?.instagram || l.socials?.facebook))}
                          onClick={() => void enrichLeadSocials(osmLeads)}
                        >
                          {enrichingSocials ? 'Grabbing socials…' : 'Grab more socials'}
                        </button>
                      </div>
                      <ul className="discovered-list">
                        {[...osmLeads]
                          .filter(biz => {
                            const cat = biz.category as Category;
                            if (!preferredCategories.includes(cat)) return false;
                            if (category !== 'all' && cat !== category) return false;
                            if (hasDealsOnly && !matchDealForLead(biz.name, deals) && biz.crawlState !== 'deal') return false;
                            return true;
                          })
                          .sort((a, b) => Number(Boolean(matchDealForLead(b.name, deals))) - Number(Boolean(matchDealForLead(a.name, deals))))
                          .slice(0, 25)
                          .map(biz => {
                          const matchedDeal = matchDealForLead(biz.name, deals);
                          const crawlTarget = biz.website_url || biz.socials?.x || biz.socials?.instagram || biz.socials?.facebook || '';
                          return (
                            <li key={`${biz.name}-${biz.coords.lat}-${biz.coords.lon}`} className="discovered-item">
                              <button
                                type="button"
                                className="lead-name"
                                onClick={() => focusOsmLead(biz)}
                                title="Fly map to this location"
                              >
                                {biz.name} ⌖
                                {matchedDeal && <span className="registered-pill" style={{ marginLeft: 6 }}>Brand has a deal</span>}
                              </button>
                              {matchedDeal && (
                                <span className="deal-submeta">
                                  {matchedDeal.offer_summary}
                                  {!matchedDeal.location_id && <em> (matched by name; not confirmed for this address)</em>}
                                </span>
                              )}
                              <span className="deal-submeta">
                                {CATEGORY_LABELS[biz.category as Category] ?? biz.category}
                                {biz.address ? ` · ${biz.address}` : ''}
                              </span>
                              {biz.crawlNote && <span className="deal-submeta">{biz.crawlNote}</span>}
                              {biz.website_url && (
                                <a href={biz.website_url} target="_blank" rel="noopener noreferrer">{biz.website_url} ↗</a>
                              )}
                              {(biz.socials?.x || biz.socials?.instagram || biz.socials?.facebook) && (
                                <div className="lead-socials">
                                  {biz.socials?.x && (
                                    <a href={biz.socials.x} target="_blank" rel="noopener noreferrer" className="social-pill social-pill--x">
                                      X ↗
                                    </a>
                                  )}
                                  {biz.socials?.instagram && (
                                    <a href={biz.socials.instagram} target="_blank" rel="noopener noreferrer" className="social-pill">
                                      IG ↗
                                    </a>
                                  )}
                                  {biz.socials?.facebook && (
                                    <a href={biz.socials.facebook} target="_blank" rel="noopener noreferrer" className="social-pill">
                                      FB ↗
                                    </a>
                                  )}
                                </div>
                              )}
                              <div className="discovered-actions">
                                {biz.crawlState === 'deal' ? (
                                  <button type="button" onClick={() => setAppMode('find')}>
                                    Review deal in pipeline →
                                  </button>
                                ) : biz.crawlState === 'crawling' ? (
                                  <span className="registered-pill">Crawling…</span>
                                ) : biz.crawlState === 'queued' ? (
                                  <span className="registered-pill">Queued…</span>
                                ) : biz.already_registered ? (
                                  <span className="registered-pill">Checked ✓</span>
                                ) : crawlTarget ? (
                                  <button type="button" onClick={() => enqueueLeadCrawl(biz, crawlTarget)}>
                                    Queue site
                                  </button>
                                ) : null}
                                {biz.socials?.x && (
                                  <button type="button" onClick={() => enqueueLeadCrawl(biz, biz.socials!.x!)}>
                                    Queue X
                                  </button>
                                )}
                              </div>
                            </li>
                          );
                        })}
                      </ul>
                      {osmLeads.length > 25 && (
                        <p className="deal-submeta">Showing first 25 of {osmLeads.length} mapped dots (all {osmLeads.length} are plotted on the map).</p>
                      )}
                    </div>
                  )}
                  {discovered && (
                    <div className="discovered-box" aria-label="Discovered public sources">
                      <div className="discovered-head">
                        <strong>Discovered leads · {discovered.area_label}</strong>
                        <button type="button" className="tui-link-btn" onClick={() => setDiscovered(null)}>Hide</button>
                      </div>
                      {discovered.sources.length === 0 ? (
                        <p className="deal-submeta">No public deal URLs found for this area.</p>
                      ) : (
                        <ul className="discovered-list">
                          {discovered.sources.map(src => (
                            <li key={src.url} className="discovered-item">
                              <a href={src.url} target="_blank" rel="noopener noreferrer">{src.title || src.url} ↗</a>
                              <span className="deal-submeta">{src.reason}</span>
                              <div className="discovered-actions">
                                {src.already_registered ? (
                                  <span className="registered-pill">Already registered ✓</span>
                                ) : (
                                  <button type="button" onClick={() => sendToPipeline(src.url)}>
                                    Send to pipeline →
                                  </button>
                                )}
                              </div>
                            </li>
                          ))}
                        </ul>
                      )}
                    </div>
                  )}
                  {loading && <p className="empty-results">Loading registered deals…</p>}
                  {!loading && groupedDeals.length === 0 && (
                    <p className="empty-results">
                      No registered deals match this area/filter. Switch to <strong>Find &amp; Add Deals</strong> or clear the 20-mi area filter.
                    </p>
                  )}
                  <ul className="place-list">
                    {groupedDeals.map(({ primary: deal, locations }) => {
                      const singleLoc = locations.length === 1 ? locations[0] : null;
                      const activeInGroup = locations.some(loc => selectedDealID === `${loc.listing_id}:${loc.location_id}`);
                      const scopeLabel = deal.scope === 'national_franchise'
                        ? (locations.length === 0 ? 'National · participating locations' : 'National brand')
                        : (singleLoc?.city ? `${singleLoc.city}, ${singleLoc.state}` : 'Local');

                      const verTags = (
                        <span className="deal-ver-badges">
                          {deal.human_override ? (
                            <span className="ver-pill ver-pill--human" title={`${deal.human_override.reason} (checks said: ${deal.human_override.problem})`}>
                              Override · {deal.human_override.username} · {new Date(deal.human_override.at).toLocaleDateString()}
                            </span>
                          ) : (
                            deal.human_verified && <span className="ver-pill ver-pill--human">Human ✓</span>
                          )}
                          {deal.ai_verified && <span className="ver-pill ver-pill--ai">AI ✓</span>}
                        </span>
                      );

                      const sourceLink = deal.evidence_url ? (
                        <a
                          href={deal.evidence_url}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="deal-source-link"
                          onClick={e => e.stopPropagation()}
                        >
                          Source: {deal.source_name || (() => {
                            try { return new URL(deal.evidence_url).hostname.replace(/^www\./, ''); } catch { return 'link'; }
                          })()} ↗
                        </a>
                      ) : null;

                      if (locations.length <= 1) {
                        const target = singleLoc ?? deal;
                        const isSelected = activeInGroup || selectedDealID === `${deal.listing_id}:${deal.location_id}`;
                        return (
                          <li key={deal.listing_id} className={`place-row${isSelected ? ' place-row--active' : ''}`} onClick={() => focusDeal(target)}>
                            <span className={`deal-dot deal-dot--${deal.status}`} aria-hidden="true" />
                            <div className="place-row-details">
                              <span className="place-row-head">
                                <strong>{deal.business_name}</strong>
                                {verTags}
                              </span>
                              <span>{deal.offer_summary}</span>
                              <span className="deal-submeta">
                                {STATUS_LABELS[deal.status]} · {CATEGORY_LABELS[deal.category]} · {singleLoc?.city ? `${singleLoc.city}, ${singleLoc.state}` : scopeLabel}
                              </span>
                              <HistoryBadge strength={deal.history_strength} years={deal.recorded_years} />
                              {sourceLink}
                            </div>
                          </li>
                        );
                      }

                      return (
                        <li key={deal.listing_id} className={`place-row place-row--group${activeInGroup ? ' place-row--active' : ''}`}>
                          <span className={`deal-dot deal-dot--${deal.status}`} aria-hidden="true" />
                          <div className="place-row-details">
                            <span className="place-row-head">
                              <strong>{deal.business_name}</strong>
                              {verTags}
                            </span>
                            <span>{deal.offer_summary}</span>
                            <span className="deal-submeta">
                              {STATUS_LABELS[deal.status]} · {CATEGORY_LABELS[deal.category]} · {scopeLabel}
                            </span>
                            <HistoryBadge strength={deal.history_strength} years={deal.recorded_years} />
                            {sourceLink}
                            <div className="deal-loc-pills" role="group" aria-label={`${deal.business_name} locations`}>
                              {locations.map(loc => {
                                const locKey = `${loc.listing_id}:${loc.location_id}`;
                                return (
                                  <button
                                    key={locKey}
                                    type="button"
                                    className="deal-loc-pill"
                                    aria-pressed={selectedDealID === locKey}
                                    onClick={() => focusDeal(loc)}
                                  >
                                    {loc.city ? `${loc.city}, ${loc.state}` : loc.metro}
                                  </button>
                                );
                              })}
                            </div>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                </section>
              )}

              {sidebarView === 'itinerary' && (
                <section className="results-content itinerary-panel" aria-label="AI Veterans Day itinerary">
                  {planningRoute && <p className="empty-results">Building your trip…</p>}
                  {/* The steps stay after a failure, to show where it stopped. */}
                  {(planningRoute || (routeError && !itinerary)) && tripSteps.length > 0 && (
                    <ul className="trip-steps" aria-live="polite" aria-label="Trip progress">
                      {tripSteps.map(s => (
                        <li key={s.key} className={`trip-step trip-step--${s.state}`}>
                          <span className="trip-step-mark" aria-hidden="true">
                            {s.state === 'running' && planningRoute ? <span className="search-spinner" /> : STEP_MARKS[s.state]}
                          </span>
                          <div>
                            <strong>{s.label}</strong> <span className="deal-submeta">{STEP_STATE_LABELS[s.state]}</span>
                            <div className="deal-submeta">{s.detail}</div>
                          </div>
                        </li>
                      ))}
                    </ul>
                  )}
                  {routeError && <p className="empty-results source-intake-error">{routeError}</p>}
                  {routeError && !planningRoute && !itinerary && (
                    <div className="trip-retry">
                      <button
                        type="button"
                        onClick={() => {
                          const last = lastTripRef.current;
                          if (last) void generateItinerary(last.conditions, last.start);
                        }}
                      >
                        Try again
                      </button>
                      <button type="button" onClick={openPlanner}>Change conditions</button>
                    </div>
                  )}
                  {!planningRoute && !itinerary && !routeError && (
                    <p className="empty-results">Click <strong>Plan route (AI)</strong> to generate a timed Veterans Day itinerary from registered deals.</p>
                  )}
                  {itinerary && (
                    <div className="itinerary-body">
                      <button type="button" onClick={openPlanner}>Change conditions &amp; regenerate</button>
                      {itinerary.incomplete && (
                        <div className="trip-incomplete" role="status">
                          <strong>Built without everything</strong>
                          <ul>
                            {itinerary.incomplete.map(note => <li key={note}>{note}</li>)}
                          </ul>
                          {locationSearch && (
                            <button
                              type="button"
                              disabled={planningRoute}
                              onClick={() => {
                                const last = lastTripRef.current;
                                if (last) void generateItinerary(last.conditions, last.start);
                              }}
                            >
                              Try again
                            </button>
                          )}
                        </div>
                      )}
                      <p className="itinerary-summary">{itinerary.summary}</p>
                      {itinerary.google_maps_url && (
                        <a href={itinerary.google_maps_url} target="_blank" rel="noopener noreferrer" className="gmaps-link">
                          Navigate in Google Maps ↗
                        </a>
                      )}
                      <button type="button" onClick={() => setItinerary(null)}>Clear route</button>
                      {itinerary.trip_date && (
                        <p className="deal-submeta">
                          Planned for {new Date(`${itinerary.trip_date}T00:00:00`).toLocaleDateString(undefined, { weekday: 'long', month: 'long', day: 'numeric', year: 'numeric' })}.
                          Saved offers are 2026 listings{itinerary.trip_date.startsWith('2026') ? '' : ' and are not confirmed for this date'}.
                        </p>
                      )}
                      <TripReport report={itinerary} />
                      <h3 className="report-stops-head">Your stops</h3>
                      {itinerary.location_credit && <p className="deal-submeta">Locations: {itinerary.location_credit}</p>}
                      <ol className="itinerary-stops">
                        {(itinerary.stops ?? []).map(stop => (
                          <li key={`${stop.order}-${stop.business_name}`}>
                            <strong>{stop.business_name}</strong>
                            {stop.evidence_url ? (
                              <a className="stop-deal-link" href={stop.evidence_url} target="_blank" rel="noopener noreferrer">
                                {stop.offer_summary} ↗
                              </a>
                            ) : (
                              <div>{stop.offer_summary}</div>
                            )}
                            <div className="deal-submeta">
                              {stop.evidence_url ? `Deal source: ${stop.source_name || new URL(stop.evidence_url).hostname}` : 'No source link saved for this deal'}
                              {itinerary.start && (
                                <> · <button type="button" className="stop-map-link" onClick={() => focusStop(stop)}>Show on map ⌖</button></>
                              )}
                            </div>
                            <div className="deal-submeta">
                              {itinerary.start ? `${stop.leg_miles.toFixed(1)} mi · ` : ''}{stop.address || (stop.name_matched ? 'No street address listed' : 'No confirmed address')}
                            </div>
                            {itinerary.start && (
                              <div className="stop-times">
                                <strong>Arrive about {clockText(stop.arrive_minute)}</strong> · {stop.travel_minutes} min travel · about {stop.dwell_minutes} min there
                                {stop.wait_minutes > 0 && <> · wait {stop.wait_minutes} min, start {clockText(stop.begin_minute)}</>}
                                <div className="deal-submeta">{stop.time_note}</div>
                              </div>
                            )}
                            {stop.hours_note && <div className="deal-submeta">Offer: {stop.hours_note}</div>}
                            {itinerary.start && (
                              <div className="deal-submeta">{stop.opening_hours ? `Usual hours: ${stop.opening_hours}` : 'Opening hours not listed'}</div>
                            )}
                            {stop.location_found_on && <div className="deal-submeta">Saved location, retrieved {stop.location_found_on}.</div>}
                            {stop.name_matched && <div className="deal-submeta"><em>Matched by name. Not confirmed for this offer; call ahead.</em></div>}
                            <div className="deal-submeta">
                              <HistoryBadge strength={stop.history_strength} years={stop.recorded_years} /> ID: {stop.id_required.replace(/_/g, ' ')}
                            </div>
                          </li>
                        ))}
                      </ol>
                    </div>
                  )}
                </section>
              )}
            </aside>
          </div>
        </section>
      )}
    </main>
  );
}

createRoot(document.getElementById('root')!).render(
  <ErrorBoundary scope="App root (main.tsx)">
    <App />
  </ErrorBoundary>,
);
