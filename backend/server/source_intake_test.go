package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSourceIntakeLocalOnlyAndDatabaseOptional(t *testing.T) {
	mux := http.NewServeMux()
	registerSourceIntake(mux, nil, nil, nil, 0, SourceIntakeSettings{Timezone: "UTC"})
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
