package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"

	"github.com/mjsigg/raft-takehome/backend/config"
)

// requireLogin asks for the one shared login before serving anything, including reads:
// saved source checks and the event log are not meant for strangers.
func requireLogin(login config.Login, next http.Handler) http.Handler {
	wantUser := sha256.Sum256([]byte(login.Username))
	wantPassword := sha256.Sum256([]byte(login.Password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		gotUser := sha256.Sum256([]byte(username))
		gotPassword := sha256.Sum256([]byte(password))
		// Both are always compared, in constant time.
		match := subtle.ConstantTimeCompare(gotUser[:], wantUser[:]) & subtle.ConstantTimeCompare(gotPassword[:], wantPassword[:])
		if !ok || match != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Veterans Day Planner demo", charset="UTF-8"`)
			writeError(w, http.StatusUnauthorized, "Sign in to use this demo.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
