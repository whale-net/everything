package main

import (
	"context"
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
	urls   URLSigner
	broker BrokerEndpoint
	now    func() time.Time
}

func NewServer(store Store, signer Signer, cfg TokenConfig) *Server {
	return &Server{store: store, signer: signer, cfg: cfg, urls: PassthroughURLSigner{}, now: time.Now}
}

// WithURLSigner sets how offer locations become short-lived download URLs.
func (s *Server) WithURLSigner(u URLSigner) *Server {
	s.urls = u
	return s
}

// WithBrokerEndpoint sets the MQTT endpoint advertised from /v1/token.
func (s *Server) WithBrokerEndpoint(b BrokerEndpoint) *Server {
	s.broker = b
	return s
}

// routeRegistrar is the subset of *http.ServeMux used to register routes, so
// tests can record the registered patterns.
type routeRegistrar interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

// registerRoutes declares every device-facing route; the access inventory test reads this list.
func (s *Server) registerRoutes(mux routeRegistrar) {
	mux.HandleFunc("POST /v1/enrol", s.handleEnrol)
	mux.HandleFunc("POST /v1/token", s.handleToken)
	mux.HandleFunc("POST /v1/credential/replace", s.handleReplaceCredential)
	mux.HandleFunc("GET /.well-known/jwks.json", s.handleJWKS)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}

// Handler returns the routed handler with one otelhttp span per request.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerRoutes(mux)
	return otelhttp.NewHandler(mux, "leaflab-device-api",
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + r.URL.Path }))
}

func (s *Server) handleEnrol(w http.ResponseWriter, r *http.Request) {
	var req EnrolRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !validDeviceID(req.DeviceID) || req.Code == "" || req.Credential == "" {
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !validDeviceID(req.DeviceID) || req.Credential == "" {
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
	resp := TokenResponse{Username: s.cfg.mqttUsername(req.DeviceID), ClientID: req.DeviceID, Password: tok, ExpiresAt: exp.Unix()}
	if s.broker.Host != "" {
		port, tls := s.broker.Port, s.broker.TLS
		resp.MQTTHost = s.broker.Host
		resp.MQTTPort = &port
		resp.MQTTTLS = &tls
	}
	offer, err := s.offerFor(r.Context(), req.DeviceID)
	if err != nil {
		// The error never carries the location or signed URL.
		logging.Get("token").Error("offer lookup failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	resp.Offer = offer
	writeJSON(w, http.StatusOK, resp)
}

// handleReplaceCredential stores a pending replacement for the board's current
// credential; the first token exchange using it promotes it.
func (s *Server) handleReplaceCredential(w http.ResponseWriter, r *http.Request) {
	var req ReplaceCredentialRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !validDeviceID(req.DeviceID) || req.Credential == "" ||
		req.NewCredential == "" || req.NewCredential == req.Credential {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request"})
		return
	}
	err := s.store.RegisterReplacement(r.Context(), req.DeviceID, req.Credential, req.NewCredential)
	switch {
	case errors.Is(err, ErrRefused):
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "credential refused"})
	case err != nil:
		// The error text never carries request secrets.
		logging.Get("replace").Error("register replacement failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// offerFor returns the device's queued offer with a short-lived URL, or nil.
func (s *Server) offerFor(ctx context.Context, deviceID string) (*OfferResponse, error) {
	o, err := s.store.CurrentOffer(ctx, deviceID)
	if err != nil || o == nil {
		return nil, err
	}
	url, err := s.urls.SignURL(ctx, o.Location, OfferURLTTL)
	if err != nil {
		return nil, errors.New("sign offer url failed")
	}
	return &OfferResponse{Build: o.Build, SHA256: o.SHA256, Size: o.Size, URL: url,
		URLExpiresAt: s.now().Add(OfferURLTTL).Unix()}, nil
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
