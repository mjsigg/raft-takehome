package server

// Route is a typed Go 1.22 http.ServeMux pattern ("METHOD /path").
// All HTTP routes live here as a single scannable API surface.
type Route string

const (
	// System
	RouteHealth Route = "GET /api/health"
	RouteStream Route = "GET /api/stream"
	RouteEvents Route = "GET /api/events"

	// Deals & Planner
	RouteMetros         Route = "GET /api/metros"
	RouteBusinesses     Route = "GET /api/businesses"
	RouteCreateBusiness Route = "POST /api/businesses"
	RouteDeals          Route = "GET /api/deals"

	// Triage & Live Updates
	RouteTriage           Route = "POST /api/triage"
	RouteCreateLiveUpdate Route = "POST /api/live-updates"

	// AI
	RouteItinerary Route = "POST /api/ai/itinerary"

	// Source Intake
	RouteListSourceDocuments    Route = "GET /api/source-documents"
	RouteSubmitSourceDocument   Route = "POST /api/source-documents"
	RoutePromoteSourceCandidate Route = "POST /api/source-documents/{id}/promote"
	RouteResolveSourceOffers    Route = "POST /api/source-documents/{id}/resolve"
	RouteAcceptResolution       Route = "POST /api/source-documents/{id}/resolve/accept"
	RouteDiscoverSources        Route = "POST /api/sources/discover"
	RouteScanAreaBusinesses     Route = "POST /api/sources/scan-area"
	RouteGeocode                Route = "GET /api/geocode"
	RouteEnrichSocials          Route = "POST /api/sources/enrich-socials"
)
