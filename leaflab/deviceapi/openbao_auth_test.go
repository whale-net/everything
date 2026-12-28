package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKubernetesLoginCachesAndRecoversFromRevocation(t *testing.T) {
	jwtPath := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(jwtPath, []byte("sa-jwt\n"), 0o600))

	logins, valid := 0, ""
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/kubernetes/login" {
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			assert.Equal(t, "dev-role", body["role"])
			assert.Equal(t, "sa-jwt", body["jwt"])
			logins++
			valid = fmt.Sprintf("t%d", logins)
			json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{"client_token": valid, "lease_duration": 3600}})
			return
		}
		if r.Header.Get("X-Vault-Token") != valid {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"latest_version": 1}})
	}))
	defer fake.Close()

	ts := &TransitSigner{Addr: fake.URL, Mount: "transit", Key: "k",
		Login: &KubernetesLogin{Role: "dev-role", Mount: "kubernetes", TokenPath: jwtPath}}
	for range 2 {
		_, err := ts.latestVersion(context.Background())
		require.NoError(t, err)
	}
	assert.Equal(t, 1, logins)

	valid = "revoked"
	_, err := ts.latestVersion(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, logins)
}
