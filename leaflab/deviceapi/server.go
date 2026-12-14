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
	store  Store
	signer Signer
	cfg    TokenConfig
	now    func() time.Time
}

func NewServer(store Store, signer Signer, cfg TokenConfig) *Server {
	return &Server{store: store, signer: signer, cfg: cfg, now: time.Now}
}

// Handler returns the routed handler with one otelhttp span per request.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/enrol", s.handleEnrol)
	mux.HandleFunc("POST /v1/token", s.handleToken)
	mux.HandleFunc("GET /.well-known/jwks.json", s.handleJWKS)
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

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	var req TokenRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.DeviceID == "" || req.Credential == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request"})
		return
	}
	err := s.store.Authenticate(r.Context(), req.DeviceID, req.Credential)
	if errors.Is(err, ErrRefused) {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "credential refused"})
		return
	}
	if err != nil {
		logging.Get("token").Error("authenticate failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	tok, exp, err := mintToken(r.Context(), s.signer, s.cfg, req.DeviceID, s.now())
	if err != nil {
		logging.Get("token").Error("token signing failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	writeJSON(w, http.StatusOK, TokenResponse{Username: req.DeviceID, ClientID: req.DeviceID, Password: tok, ExpiresAt: exp.Unix()})
}

func (s *Server) handleJWKS(w http.ResponseWriter, r *http.Request) {
	set, err := s.signer.PublicKeys(r.Context())
	if err != nil {
		logging.Get("jwks").Error("jwks unavailable", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, set)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
