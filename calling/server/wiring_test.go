package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
)

// TestCallingServerMuxMountsTwilioCallbacks verifies the runtime mux mounts
// Twilio's callback paths beside the operator page; without a signature they
// refuse with 403 rather than falling through to 404.
func TestCallingServerMuxMountsTwilioCallbacks(t *testing.T) {
	svc := callend.New(nil, nil, nil, callend.Config{}, nil)
	mux := newMux(nil, callend.NewCallbacks(svc, nil).Register)
	for _, path := range []string{dial.StatusCallbackPath, dial.AmdStatusCallbackPath} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("POST %s = %d, want %d", path, rec.Code, http.StatusForbidden)
			}
		})
	}
}
