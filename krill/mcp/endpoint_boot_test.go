package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcp/tools"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
)

// newBootHandler wires the original mounts and /mcp as run does, with a
// database that has no usable bound-token table, and returns the boot log.
func newBootHandler(t *testing.T, cfg config) (http.Handler, *bytes.Buffer) {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=2")
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	entities := store.New(nil)
	querier := slice.NewQuerier(entities)
	assembler := work.NewAssembler(entities.Tasks(), querier)
	m := newMounts(entities, nil, querier, assembler)
	original := server.NewHTTPHandler(m.spec, m.design, m.work, m.ops, rejectingCredentialStore{}, server.ResourceMetadataConfig{
		Resource: cfg.MCPPublicURL, AuthorizationServer: cfg.OAuthIssuer,
	})

	var log bytes.Buffer
	catalog := tools.NewCatalog(entities, nil, assembler, querier)
	endpoint := newEndpointConfig(t.Context(), cfg, pool, catalog, slog.New(slog.NewTextHandler(&log, nil)))
	return server.WithEndpoint(original, endpoint), &log
}

func bootGet(h http.Handler, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer some-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestEndpointBoot_MissingTableRefusesEveryToken(t *testing.T) {
	h, log := newBootHandler(t, config{MCPPublicURL: "https://krill.example.test", OAuthIssuer: "https://ui.example.test"})

	assert.Equal(t, 1, strings.Count(log.String(), "level=WARN"), log.String())
	w := bootGet(h, "/mcp?mode=readonly")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Header().Get("WWW-Authenticate"), "https://krill.example.test/.well-known/oauth-protected-resource/mcp?mode=readonly")

	assert.Equal(t, http.StatusOK, bootGet(h, "/healthz").Code)
	assert.Equal(t, `Bearer error="invalid_token", resource_metadata="https://krill.example.test/.well-known/oauth-protected-resource"`,
		bootGet(h, "/mcp/spec").Header().Get("WWW-Authenticate"))
}

func TestEndpointBoot_NoPublicURLFailsClosed(t *testing.T) {
	h, log := newBootHandler(t, config{OAuthIssuer: "https://ui.example.test"})

	assert.Equal(t, 1, strings.Count(log.String(), "KRILL_MCP_PUBLIC_URL"), log.String())
	w := bootGet(h, "/mcp")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.NotContains(t, w.Header().Get("WWW-Authenticate"), "resource_metadata", "there is no URL to sign in for")
	assert.Equal(t, http.StatusBadRequest, bootGet(h, "/mcp?personas=nope").Code)
	assert.Equal(t, http.StatusNotFound, bootGet(h, "/.well-known/oauth-protected-resource/mcp").Code)

	assert.Equal(t, http.StatusOK, bootGet(h, "/healthz").Code)
	for _, mount := range []string{"spec", "design", "work", "ops"} {
		assert.Equal(t, http.StatusUnauthorized, bootGet(h, "/mcp/"+mount).Code, mount)
	}
}
