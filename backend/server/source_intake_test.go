package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/config"
)

func TestSourceIntakeLocalOnlyAndDatabaseOptional(t *testing.T) {
	mux := http.NewServeMux()
	registerSourceIntake(mux, nil, nil, nil, 0, SourceIntakeSettings{Timezone: "UTC", Access: config.AccessLocal})
	for _, tc := range []struct {
		name, method, host, peer, origin string
		wantStatus                       int
		wantBody                         string
	}{
		{"local registry disabled", "GET", "127.0.0.1:8080", "127.0.0.1:51234", "", 200, `"enabled":false`},
		{"local submit needs database", "POST", "127.0.0.1:8080", "127.0.0.1:51234", "http://127.0.0.1:8080", 503, "requires the map database"},
		{"remote peer", "GET", "127.0.0.1:8080", "192.0.2.10:51234", "", 403, "local map"},
		{"external host", "POST", "publisher.example", "127.0.0.1:51234", "", 403, "same-origin"},
		{"other origin", "POST", "127.0.0.1:8080", "127.0.0.1:51234", "https://publisher.example", 403, "same-origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, "http://"+tc.host+"/api/source-documents", nil)
			request.RemoteAddr = tc.peer
			if tc.origin != "" {
				request.Header.Set("Origin", tc.origin)
			}
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != tc.wantStatus || !strings.Contains(response.Body.String(), tc.wantBody) {
				t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestResolveNeedsLocalRequestAndKeys(t *testing.T) {
	mux := http.NewServeMux()
	registerSourceIntake(mux, nil, nil, nil, 0, SourceIntakeSettings{Access: config.AccessLocal})
	for origin, want := range map[string]int{"": 503, "https://publisher.example": 403} {
		request := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/source-documents/x/resolve", strings.NewReader("{}"))
		request.RemoteAddr = "127.0.0.1:51234"
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != want {
			t.Errorf("%q: %d %s", origin, response.Code, response.Body.String())
		}
	}
}

func TestSourceDiscoveryProviderRequirements(t *testing.T) {
	mux := http.NewServeMux()
	registerSourceIntake(mux, nil, nil, nil, 0, SourceIntakeSettings{Access: config.AccessLocal, MaxRequestBytes: 1024})
	for _, tc := range []struct {
		body, message string
		status        int
	}{
		{`{"query":"San Antonio"}`, "ANTHROPIC_API_KEY", http.StatusServiceUnavailable},
		{`{"provider":"youtube","query":"San Antonio"}`, "YOUTUBE_API_KEY", http.StatusServiceUnavailable},
		{`{"provider":"bluesky"}`, "Enter a city", http.StatusBadRequest},
		{`{"provider":"unknown","query":"San Antonio"}`, "Unknown discovery provider", http.StatusBadRequest},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/sources/discover", strings.NewReader(tc.body))
		r.RemoteAddr = "127.0.0.1:51234"
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, r)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.message) {
			t.Errorf("%s: %d %s", tc.body, response.Code, response.Body.String())
		}
	}
}

func TestAccessModes(t *testing.T) {
	const local, docker = "127.0.0.1:5000", "172.18.0.1:5000"
	for _, tc := range []struct {
		access             config.Access
		method, host, peer string
		want               bool
	}{
		{config.AccessLocal, "POST", "localhost:8080", local, true},
		{config.AccessLocal, "POST", "localhost:8080", docker, false},
		{config.AccessLocalContainer, "POST", "localhost:8080", docker, true},
		{config.AccessLocalContainer, "POST", "evil.example", docker, false},
		{config.AccessReadOnly, "GET", "app.example", docker, true},
		{config.AccessReadOnly, "POST", "app.example", docker, false},
		{config.AccessReadOnly, "POST", "localhost:8080", local, false},
		{"", "POST", "localhost:8080", docker, false},
	} {
		r := httptest.NewRequest(tc.method, "http://"+tc.host+"/api/source-documents", nil)
		r.RemoteAddr = tc.peer
		if got := requestAllowed(tc.access, r); got != tc.want {
			t.Errorf("%q %s %s from %s = %t, want %t", tc.access, tc.method, tc.host, tc.peer, got, tc.want)
		}
	}
}
