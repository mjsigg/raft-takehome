package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/config"
)

func TestRequireLogin(t *testing.T) {
	h := requireLogin(config.Login{Username: "demo", Password: "correct-horse-battery"},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, tc := range []struct {
		name, user, password string
		send                 bool
		want                 int
	}{
		{name: "no login", want: 401},
		{name: "wrong password", user: "demo", password: "nope", send: true, want: 401},
		{name: "wrong user", user: "admin", password: "correct-horse-battery", send: true, want: 401},
		{name: "right login", user: "demo", password: "correct-horse-battery", send: true, want: 204},
	} {
		for _, method := range []string{"GET", "POST"} {
			r := httptest.NewRequest(method, "/api/events", nil)
			if tc.send {
				r.SetBasicAuth(tc.user, tc.password)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Errorf("%s %s: %d, want %d", method, tc.name, w.Code, tc.want)
			}
		}
	}
}

func TestPasswordModeSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		name, origin, proto, site string
		want                      bool
	}{
		{name: "https page behind Cloud Run", origin: "https://app.example", proto: "https", want: true},
		{name: "plain http page", origin: "http://app.example", want: true},
		{name: "no origin", want: true},
		{name: "another site", origin: "https://evil.example", proto: "https", want: false},
		{name: "http origin on an https request", origin: "http://app.example", proto: "https", want: false},
		{name: "cross-site fetch", site: "cross-site", want: false},
	} {
		r := httptest.NewRequest("POST", "/api/source-documents", nil)
		r.Host, r.RemoteAddr = "app.example", "10.0.0.9:4000"
		for key, value := range map[string]string{"Origin": tc.origin, "X-Forwarded-Proto": tc.proto, "Sec-Fetch-Site": tc.site} {
			if value != "" {
				r.Header.Set(key, value)
			}
		}
		if got := requestAllowed(config.AccessPassword, r); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
