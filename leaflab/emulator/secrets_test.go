package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/secretscheck"
	"github.com/whale-net/everything/libs/go/logging"
)

type staticCode string

func (s staticCode) NewCode(context.Context) (string, error) { return string(s), nil }

// TestPlantedSecretsNeverLeak runs the board's enrol and login calls against
// a device API that fails and echoes the request secrets and a broker JWT in
// its response bodies; the emulator's errors and logs must carry none of them.
func TestPlantedSecretsNeverLeak(t *testing.T) {
	capt := secretscheck.Install(t)
	const code, jwt = "PLANTEDCODE-4821", "PLANTEDJWT.eyJhbGciOiJSUzI1NiJ9.sig91"
	mode := "refuse"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		switch mode {
		case "refuse":
			w.WriteHeader(http.StatusForbidden)
		case "garbage":
			w.WriteHeader(http.StatusOK)
		}
		fmt.Fprintf(w, "echo %s password=%s", buf[:n], jwt)
	}))
	t.Cleanup(srv.Close)

	a, err := NewAuthenticator(srv.URL, "leaflab-aaaaaaaaaaaa", staticCode(code))
	require.NoError(t, err)
	logger := logging.Get("leaflab-emulator")

	ctx := context.Background()
	for _, m := range []string{"refuse", "garbage"} {
		mode = m
		if err := a.enrolOnce(ctx); err != nil {
			logger.Error("board enrolment failed; skipping board", "device_id", a.deviceID, "error", err)
		}
		_, err := a.Refresh(ctx)
		require.Error(t, err)
		logger.Error("broker login unavailable", "device_id", a.deviceID, "error", err)
	}
	srv.Close()
	_, err = a.Refresh(ctx)
	require.Error(t, err)
	logger.Warn("broker login renewal failed; will retry", "device_id", a.deviceID, "error", err)

	capt.AssertNoLeaks(t,
		secretscheck.Secret{Kind: "enrolment code", Value: code},
		secretscheck.Secret{Kind: "device credential", Value: a.credential},
		secretscheck.Secret{Kind: "broker JWT", Value: jwt},
	)
	assert.NotEmpty(t, capt.Logs())
}
