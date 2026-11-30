import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import L from 'leaflet';
import 'leaflet/dist/leaflet.css';
import './styles.css';
import { ErrorBoundary } from './error-boundary';
import { SourceIntake } from './source-intake';

const API = {
  metros: '/api/metros',
  deals: '/api/deals',
  planner: '/api/planner',
  itinerary: '/api/ai/itinerary',
  discoverSources: '/api/sources/discover',
  scanArea: '/api/sources/scan-area',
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
  active: 'Confirmed',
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

type NavigatorDeal = {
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

type PlannerBusiness = {
  business_id: string;
  business_name: string;
  scope: 'national_franchise' | 'local';
  category: Category;
  location_count: number;
  years_active: number;
  active_years: number[];
  last_active_year: number;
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
};

type Itinerary = {
  metro: string;
  provider: string;
  model_name: string;
  summary: string;
  stops: ItineraryStop[];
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
  crawlState?: 'idle' | 'crawling' | 'deal' | 'irrelevant' | 'error';
  crawlNote?: string;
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
  const markers = useRef(new Map<string, L.Marker>());
  const pendingPopupKey = useRef<string | null>(null);

  const [appMode, setAppMode] = useState<'plan' | 'find'>('plan');
  const [metros, setMetros] = useState<Metro[]>([]);
  const [selectedMetro, setSelectedMetro] = useState<string>('');
  const [searchArea, setSearchArea] = useState<L.LatLng | null>(null);
  const [category, setCategory] = useState<Category | 'all'>('all');
  const [preferredCategories, setPreferredCategories] = useState<Category[]>(loadPreferredCategories);
  const [prefsOpen, setPrefsOpen] = useState(false);
  const [statusFilter, setStatusFilter] = useState<ListingStatus | 'all'>('all');
  const [deals, setDeals] = useState<NavigatorDeal[]>([]);
  const [planner, setPlanner] = useState<PlannerBusiness[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [selectedDealID, setSelectedDealID] = useState<string | null>(null);
  const [selectedChainDeal, setSelectedChainDeal] = useState<NavigatorDeal | null>(null);
  const [mapZoom, setMapZoom] = useState(10);
  const [sidebarView, setSidebarView] = useState<'deals' | 'planner' | 'itinerary'>('deals');
  const [refreshTick, setRefreshTick] = useState(0);

  const [itinerary, setItinerary] = useState<Itinerary | null>(null);
  const [planningRoute, setPlanningRoute] = useState(false);
  const [routeError, setRouteError] = useState('');

  const [discovering, setDiscovering] = useState(false);
  const [discoverError, setDiscoverError] = useState('');
  const [discovered, setDiscovered] = useState<DiscoverSourcesResponse | null>(null);
  const [scanningOSM, setScanningOSM] = useState(false);
  const [crawlingBatch, setCrawlingBatch] = useState(false);
  const [osmError, setOsmError] = useState('');
  const [osmLeads, setOsmLeads] = useState<LocalBusinessLead[]>([]);
  const [bgTask, setBgTask] = useState<BgTask | null>(null);
  const [bgNow, setBgNow] = useState(Date.now());
  const [pendingSourceURL, setPendingSourceURL] = useState('');

  useEffect(() => {
    if (!bgTask || bgTask.state !== 'running') return;
    const id = window.setInterval(() => setBgNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [bgTask]);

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

  // Load registered deals and planner summary from Postgres whenever metro or refreshTick changes.
  useEffect(() => {
    const controller = new AbortController();
    const qs = selectedMetro ? `?metro=${encodeURIComponent(selectedMetro)}` : '';
    setLoading(true);
    setLoadError('');

    Promise.all([
      fetch(`${API.deals}${qs}`, { signal: controller.signal }).then(r => (r.ok ? r.json() : Promise.reject())),
      fetch(`${API.planner}${qs}`, { signal: controller.signal }).then(r => (r.ok ? r.json() : Promise.reject())),
    ])
      .then(([dealsRes, plannerRes]: [{ deals?: NavigatorDeal[] }, { businesses?: PlannerBusiness[] }]) => {
        setDeals(Array.isArray(dealsRes.deals) ? dealsRes.deals : []);
        setPlanner(Array.isArray(plannerRes.businesses) ? plannerRes.businesses : []);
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
    const instance = L.map(mapElement.current, { center: DEFAULT_CENTER, zoom: 10 });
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

  // Render OSM local business lead dots on the map as category chunks stream in.
  useEffect(() => {
    const layer = osmLayer.current;
    if (!layer) return;
    layer.clearLayers();
    for (const lead of osmLeads) {
      if (!lead.coords || (lead.coords.lat === 0 && lead.coords.lon === 0)) continue;
      const stateClass = lead.crawlState ?? 'idle';
      const icon = L.divIcon({
        className: 'map-pin-wrapper',
        html: `<span class="osm-dot osm-dot--${stateClass}"></span>`,
        iconSize: [14, 14],
        iconAnchor: [7, 7],
      });
      L.marker([lead.coords.lat, lead.coords.lon], { icon })
        .bindPopup(() => leadPopup(lead), { minWidth: 250, maxWidth: 280 })
        .addTo(layer);
    }
  }, [osmLeads, appMode]);

  // Draw route polyline when an AI itinerary is active.
  useEffect(() => {
    const layer = routeLayer.current;
    if (!layer) return;
    layer.clearLayers();
    if (!itinerary || itinerary.stops.length < 2) return;
    const points: L.LatLngExpression[] = itinerary.stops
      .filter(s => s.coords && (s.coords.lat !== 0 || s.coords.lon !== 0))
      .map(s => [s.coords.lat, s.coords.lon]);
    if (points.length >= 2) {
      L.polyline(points, { color: '#076854', weight: 3, dashArray: '6 6' }).addTo(layer);
    }
  }, [itinerary]);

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

  async function generateItinerary() {
    setPlanningRoute(true);
    setRouteError('');
    setSidebarView('itinerary');
    try {
      const response = await fetch(API.itinerary, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          metro: selectedMetro,
          max_stops: 5,
          categories: category === 'all' ? preferredCategories : [category],
        }),
      });
      if (!response.ok) {
        const problem: { error?: string } = await response.json().catch(() => ({}));
        setRouteError(problem.error || 'Could not generate itinerary.');
        return;
      }
      setItinerary(await response.json());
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
    setBgNow(startedAt);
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
        setDiscoverError(msg);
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
      setDiscoverError(msg);
      setBgTask({ kind: 'web', state: 'error', label: 'Web search failed', startedAt, error: msg });
    } finally {
      setDiscovering(false);
    }
  }

  async function scanLocalShops() {
    const center = searchArea ?? mapRef.current?.getCenter();
    if (!center || scanningOSM) return;
    const startedAt = Date.now();
    const catsToScan: Category[] = category === 'all' ? [...preferredCategories] : [category];
    setScanningOSM(true);
    setOsmError('');
    setOsmLeads([]);
    setBgNow(startedAt);

    const seen = new Set<string>();
    let totalFound = 0;
    const errors: string[] = [];

    try {
      for (let i = 0; i < catsToScan.length; i++) {
        const cat = catsToScan[i];
        const catLabel = CATEGORY_LABELS[cat];
        setBgTask({
          kind: 'osm',
          state: 'running',
          label: `Dots ${i + 1}/${catsToScan.length} (${catLabel}) · ${totalFound} mapped`,
          startedAt,
        });
        try {
          const response = await fetch(API.scanArea, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              lat: center.lat,
              lon: center.lng,
              radius_meters: 14_000,
              category: cat,
              limit: 40,
            }),
          });
          if (!response.ok) {
            const problem: { error?: string } = await response.json().catch(() => ({}));
            errors.push(`${catLabel}: ${problem.error || 'scan failed'}`);
            continue;
          }
          const data: ScanAreaResponse = await response.json();
          const fresh: LocalBusinessLead[] = [];
          for (const biz of data.businesses ?? []) {
            const key = `${biz.name.toLowerCase()}|${biz.website_url || ''}`;
            if (seen.has(key)) continue;
            seen.add(key);
            fresh.push({ ...biz, crawlState: biz.already_registered ? 'irrelevant' : 'idle' });
          }
          if (fresh.length > 0) {
            totalFound += fresh.length;
            setOsmLeads(prev => [...prev, ...fresh]);
          }
        } catch {
          errors.push(`${catLabel}: network error`);
        }
      }

      if (errors.length > 0) {
        setOsmError(errors.join(' · '));
      }
      setBgTask({
        kind: 'osm',
        state: totalFound > 0 || errors.length === 0 ? 'done' : 'error',
        label: `Local shops mapped (${catsToScan.length} cat${catsToScan.length === 1 ? '' : 's'})`,
        startedAt,
        elapsedSec: Math.max(1, Math.round((Date.now() - startedAt) / 1000)),
        count: totalFound,
        error: errors[0],
      });
    } finally {
      setScanningOSM(false);
    }
  }

  async function crawlNextBatch(batchSize = 5) {
    if (crawlingBatch) return;
    const targets = osmLeads
      .map((lead, idx) => ({ lead, idx }))
      .filter(({ lead }) => !lead.already_registered && lead.website_url && (!lead.crawlState || lead.crawlState === 'idle'))
      .slice(0, batchSize);
    if (targets.length === 0) return;

    const startedAt = Date.now();
    setCrawlingBatch(true);
    setBgNow(startedAt);
    let dealsFound = 0;

    try {
      for (let i = 0; i < targets.length; i++) {
        const { lead, idx } = targets[i];
        setBgTask({
          kind: 'osm',
          state: 'running',
          label: `Crawling ${i + 1}/${targets.length}: ${lead.name}`,
          startedAt,
        });
        setOsmLeads(prev => prev.map((item, j) => (j === idx ? { ...item, crawlState: 'crawling', crawlNote: 'Running Jev → Claude…' } : item)));

        try {
          const res = await fetch('/api/source-documents', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ url: lead.website_url }),
          });
          if (!res.ok) {
            setOsmLeads(prev => prev.map((item, j) => (j === idx ? { ...item, crawlState: 'error', crawlNote: `HTTP ${res.status}` } : item)));
            continue;
          }
          const doc: { outcome?: string; candidates?: unknown[]; gate_kind?: string; gate_confidence?: number } = await res.json();
          const hasDeals = doc.outcome === 'candidates_produced' && Array.isArray(doc.candidates) && doc.candidates.length > 0;
          if (hasDeals) dealsFound++;
          const note = hasDeals
            ? `${doc.candidates!.length} deal candidate${doc.candidates!.length === 1 ? '' : 's'} extracted`
            : doc.outcome === 'irrelevant'
              ? `Filtered by Jev (${doc.gate_kind || 'unrelated'})`
              : doc.outcome || 'Checked';
          setOsmLeads(prev => prev.map((item, j) => (j === idx ? {
            ...item,
            already_registered: true,
            crawlState: hasDeals ? 'deal' : 'irrelevant',
            crawlNote: note,
          } : item)));
        } catch {
          setOsmLeads(prev => prev.map((item, j) => (j === idx ? { ...item, crawlState: 'error', crawlNote: 'Network error' } : item)));
        }
      }

      setBgTask({
        kind: 'osm',
        state: 'done',
        label: `Crawled ${targets.length} shops (${dealsFound} with deals)`,
        startedAt,
        elapsedSec: Math.max(1, Math.round((Date.now() - startedAt) / 1000)),
        count: dealsFound,
      });
    } finally {
      setCrawlingBatch(false);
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

  return (
    <main>
      <header className="intro intro-bar">
        <div className="intro-titles">
          <h1>Veterans Day Planner &amp; Navigator</h1>
          <p>Click the map to search registered deals within 20 miles, or switch to Find &amp; Add Deals to register new sources.</p>
        </div>
        <div className="intro-controls">
          {bgTask && (
            <button
              type="button"
              className={`bg-task-pill bg-task-pill--${bgTask.state}`}
              onClick={openBgTaskResult}
              title={bgTask.error || 'Click to inspect discovery results'}
            >
              {bgTask.state === 'running' && <span className="search-spinner" aria-hidden="true" />}
              <span>
                {bgTask.state === 'running'
                  ? `${bgTask.label} · ${Math.max(1, Math.round((bgNow - bgTask.startedAt) / 1000))}s`
                  : bgTask.state === 'done'
                    ? `✓ ${bgTask.count ?? 0} found · ${bgTask.label} (${bgTask.elapsedSec ?? 1}s)`
                    : `✕ ${bgTask.label}`}
              </span>
            </button>
          )}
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
            onClick={() => setPrefsOpen(true)}
            title="Choose which deal categories you want to track and scan"
          >
            ⚙ Preferences{preferredCategories.length < ALL_CATEGORIES.length ? ` (${preferredCategories.length}/${ALL_CATEGORIES.length})` : ''}
          </button>
        </div>
      </header>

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

      {appMode === 'find' ? (
        <section className="explorer explorer--find" aria-label="Find and add deals">
          <ErrorBoundary scope="SourceIntake workspace (source-intake.tsx)" onReset={() => setAppMode('plan')}>
            <SourceIntake
              embedded
              initialURL={pendingSourceURL}
              onClose={() => {
                setAppMode('plan');
                setRefreshTick(t => t + 1);
              }}
            />
          </ErrorBoundary>
        </section>
      ) : (
        <section className="explorer" aria-label="Deals explorer">
          <div className="toolbar">
            <div className="toolbar-controls">
              <div className="actions">
                <label className="category-filter">
                  <span>Metro</span>
                  <select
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
                <label className="category-filter">
                  <span>Category</span>
                  <select value={category} onChange={e => setCategory(e.target.value as Category | 'all')}>
                    <option value="all">All categories</option>
                    {Object.entries(CATEGORY_LABELS).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
                  </select>
                </label>
                <label className="category-filter">
                  <span>Status</span>
                  <select value={statusFilter} onChange={e => setStatusFilter(e.target.value as ListingStatus | 'all')}>
                    <option value="all">All statuses</option>
                    {Object.entries(STATUS_LABELS).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
                  </select>
                </label>
                {searchArea && (
                  <>
                    <button type="button" onClick={() => void discoverAreaSources()} disabled={discovering}>
                      {discovering ? 'Searching web…' : 'Discover web sources (AI)'}
                    </button>
                    <button type="button" onClick={() => void scanLocalShops()} disabled={scanningOSM}>
                      {scanningOSM ? 'Scanning OSM…' : 'Scan local shops (OSM)'}
                    </button>
                    <button type="button" onClick={() => { setSearchArea(null); setDiscovered(null); setOsmLeads([]); }}>
                      Clear 20-mi area ✕
                    </button>
                  </>
                )}
              </div>
              <div className="actions">
                <button type="button" className="search-button" onClick={() => void generateItinerary()} disabled={planningRoute}>
                  {planningRoute ? 'Planning…' : 'Plan route (AI)'}
                </button>
              </div>
            </div>
            {loadError && <p className="area-status source-intake-error" role="alert">{loadError}</p>}
          </div>

          <div className="explorer-body">
            <div className="map-stage">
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
            <aside className="results" aria-label="Deals sidebar">
              <div className="sidebar-views" role="group" aria-label="Sidebar view">
                <button type="button" aria-pressed={sidebarView === 'deals'} onClick={() => setSidebarView('deals')}>
                  Deals ({groupedDeals.length})
                </button>
                <button type="button" aria-pressed={sidebarView === 'planner'} onClick={() => setSidebarView('planner')}>
                  Planner ({planner.length})
                </button>
                <button type="button" aria-pressed={sidebarView === 'itinerary'} onClick={() => setSidebarView('itinerary')}>
                  Itinerary
                </button>
              </div>

              {sidebarView === 'deals' && (
                <section className="results-content" aria-label="Registered deals">
                  {discovering && <p className="empty-results">Searching the web for Veterans Day sources in this area…</p>}
                  {discoverError && <p className="empty-results source-intake-error">{discoverError}</p>}
                  {scanningOSM && <p className="empty-results">Scanning OpenStreetMap for local shops with websites/socials…</p>}
                  {osmError && <p className="empty-results source-intake-error">{osmError}</p>}
                  {osmLeads.length > 0 && (
                    <div className="discovered-box" aria-label="Local businesses from OpenStreetMap">
                      <div className="discovered-head">
                        <strong>Local shops (OSM) · {osmLeads.length} dots</strong>
                        <button type="button" className="tui-link-btn" onClick={() => setOsmLeads([])}>Clear</button>
                      </div>
                      <div className="discovered-actions">
                        <button
                          type="button"
                          className="search-button"
                          disabled={crawlingBatch || scanningOSM || osmLeads.every(l => l.already_registered || !l.website_url)}
                          onClick={() => void crawlNextBatch(5)}
                        >
                          {crawlingBatch ? 'Crawling batch…' : 'Crawl next 5 (Jev → Claude)'}
                        </button>
                      </div>
                      <ul className="discovered-list">
                        {osmLeads.slice(0, 25).map(biz => {
                          const crawlTarget = biz.website_url || biz.socials?.facebook || biz.socials?.instagram || '';
                          return (
                            <li key={`${biz.name}-${biz.coords.lat}-${biz.coords.lon}`} className="discovered-item">
                              <strong>{biz.name}</strong>
                              <span className="deal-submeta">
                                {CATEGORY_LABELS[biz.category as Category] ?? biz.category}
                                {biz.address ? ` · ${biz.address}` : ''}
                              </span>
                              {biz.crawlNote && <span className="deal-submeta">{biz.crawlNote}</span>}
                              {biz.website_url && (
                                <a href={biz.website_url} target="_blank" rel="noopener noreferrer">{biz.website_url} ↗</a>
                              )}
                              <div className="discovered-actions">
                                {biz.crawlState === 'deal' ? (
                                  <button type="button" onClick={() => setAppMode('find')}>
                                    Review deal in pipeline →
                                  </button>
                                ) : biz.already_registered ? (
                                  <span className="registered-pill">Checked ✓</span>
                                ) : crawlTarget ? (
                                  <button type="button" onClick={() => sendToPipeline(crawlTarget)}>
                                    Send to pipeline →
                                  </button>
                                ) : null}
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

              {sidebarView === 'planner' && (
                <section className="results-content" aria-label="Multi-year planner">
                  {planner.length === 0 ? (
                    <p className="empty-results">No tracked businesses yet.</p>
                  ) : (
                    <ul className="place-list">
                      {planner.map(biz => (
                        <li key={biz.business_id} className="planner-row">
                          <strong>{biz.business_name}</strong>
                          <span className="deal-submeta">
                            {CATEGORY_LABELS[biz.category]} · {biz.years_active} yr{biz.years_active === 1 ? '' : 's'} tracked ({biz.active_years.join(', ')})
                          </span>
                        </li>
                      ))}
                    </ul>
                  )}
                </section>
              )}

              {sidebarView === 'itinerary' && (
                <section className="results-content itinerary-panel" aria-label="AI Veterans Day itinerary">
                  {planningRoute && <p className="empty-results">Synthesizing Veterans Day route…</p>}
                  {routeError && <p className="empty-results source-intake-error">{routeError}</p>}
                  {!planningRoute && !itinerary && !routeError && (
                    <p className="empty-results">Click <strong>Plan route (AI)</strong> to generate a timed Veterans Day itinerary from registered deals.</p>
                  )}
                  {itinerary && (
                    <div className="itinerary-body">
                      <p className="itinerary-summary">{itinerary.summary}</p>
                      <p className="deal-submeta">Provider: {itinerary.provider} ({itinerary.model_name})</p>
                      {itinerary.google_maps_url && (
                        <a href={itinerary.google_maps_url} target="_blank" rel="noopener noreferrer" className="gmaps-link">
                          Navigate in Google Maps ↗
                        </a>
                      )}
                      <ol className="itinerary-stops">
                        {itinerary.stops.map(stop => (
                          <li key={`${stop.order}-${stop.business_name}`}>
                            <strong>{stop.business_name}</strong>
                            <div>{stop.offer_summary}</div>
                            <div className="deal-submeta">{stop.time_window} · {stop.address || 'Participating location'}</div>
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
