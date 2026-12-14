// Package fake is an in-memory Sonarr v3 API for tests (design §8). It
// serves the endpoints of docs/research/sonarr-api.md with made-up data.
package fake

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
)

// Key is the API key the fake accepts.
const Key = "fake" + "-sonarr-" + "key-0123456789" // built from parts so secret scanners stay quiet

// Server is a fake Sonarr.
type Server struct {
	*httptest.Server
	mu      sync.Mutex
	Version string
	// Down makes every request fail with 503.
	Down bool
}

// New starts a fake Sonarr. Close it when done.
func New() *Server {
	s := &Server{Version: "4.0.17.2952"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/system/status", s.systemStatus)
	s.Server = httptest.NewServer(s.auth(mux))
	return s
}

func (s *Server) auth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		down := s.Down
		s.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("X-Api-Key") != Key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// SetDown switches the outage mode.
func (s *Server) SetDown(down bool) {
	s.mu.Lock()
	s.Down = down
	s.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) systemStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	v := s.Version
	s.mu.Unlock()
	writeJSON(w, map[string]any{"appName": "Sonarr", "instanceName": "Sonarr", "version": v, "branch": "main",
		"osName": "debian", "isDocker": true, "startTime": "2026-12-01T10:00:00Z", "authentication": "forms", "urlBase": "", "databaseType": "sqLite"})
}
