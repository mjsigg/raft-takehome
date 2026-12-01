package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnexpectedErrorsHideDetails(t *testing.T) {
	w := httptest.NewRecorder()
	writeDomainError(w, errors.New(`ERROR: relation "deal_listings" does not exist (SQLSTATE 42P01)`))
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "deal_listings") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestSecurityHeaders(t *testing.T) {
	w := httptest.NewRecorder()
	securityHeaders(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Content-Security-Policy": "frame-ancestors 'none'",
	} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}
