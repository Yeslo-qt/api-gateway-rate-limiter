package mocks

import (
	"encoding/json"
	"net/http"
)

// NewUpstreamHandler returns a lightweight upstream service used for local
// runs, Docker Compose and load tests.
func NewUpstreamHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "upstream-mock",
		})
	})

	mux.HandleFunc("GET /api/v1/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Upstream", "upstream-mock")
		writeJSON(w, http.StatusOK, map[string]string{
			"message": "pong",
			"service": "upstream-mock",
		})
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
