package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/whale-net/everything/libs/go/logging"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// Server serves the device-facing HTTPS JSON API.
type Server struct {
	store Store
	now   func() time.Time
}

func NewServer(store Store) *Server {
	return &Server{store: store, now: time.Now}
}

// Handler returns the routed handler with one otelhttp span per request.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/enrol", s.handleEnrol)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return otelhttp.NewHandler(mux, "leaflab-device-api",
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + r.URL.Path }))
}

func (s *Server) handleEnrol(w http.ResponseWriter, r *http.Request) {
	var req EnrolRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.DeviceID == "" || req.Code == "" || req.Credential == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request"})
		return
	}
	boardID, err := s.store.Enrol(r.Context(), req, s.now())
	switch {
	case errors.Is(err, ErrRefused):
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "enrolment refused"})
	case err != nil:
		// The error text never carries request secrets.
		logging.Get("enrol").Error("enrol failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
	default:
		writeJSON(w, http.StatusOK, EnrolResponse{BoardID: boardID})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
