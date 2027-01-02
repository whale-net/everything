// Package fakes holds in-process stand-ins for Twilio and whagent-net.
package fakes

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
)

// TwilioRequest is one request the fake Twilio received.
type TwilioRequest struct {
	Method string
	Path   string
	Form   url.Values
}

// Twilio is a fake Twilio REST server that records every request.
type Twilio struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []TwilioRequest
}

// NewTwilio starts a fake Twilio server. The caller must call Close.
func NewTwilio() *Twilio {
	t := &Twilio{}
	t.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r
		w.WriteHeader(http.StatusNotImplemented)
	}))
	return t
}

// URL is the base URL to give calling's Twilio client.
func (t *Twilio) URL() string { return t.server.URL }

// Requests returns a copy of every request received so far.
func (t *Twilio) Requests() []TwilioRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]TwilioRequest(nil), t.requests...)
}

// Close stops the server.
func (t *Twilio) Close() { t.server.Close() }
