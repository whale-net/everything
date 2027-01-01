package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/ui/modelassets"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

func TestModelsCSPDeclared(t *testing.T) {
	assert.Equal(t,
		"default-src 'self'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self' data: blob:",
		modelsCSP)
	for _, forbidden := range []string{"unsafe-inline", "unsafe-eval", "wasm-unsafe-eval", "http:", "https:"} {
		assert.NotContains(t, modelsCSP, forbidden)
	}
}

func TestModelDetailCSPAllowsOnlyWasm(t *testing.T) {
	assert.Contains(t, modelDetailCSP, "'wasm-unsafe-eval'")
	for _, forbidden := range []string{"'unsafe-eval'", "unsafe-inline", "http:", "https:"} {
		assert.NotContains(t, modelDetailCSP, forbidden)
	}
}

func TestModelAssetCSPWorkerOnly(t *testing.T) {
	assert.Equal(t, modelDetailCSP, modelAssetCSP("openscad_worker.js"))
	for _, name := range []string{"daisyui.css", "theme.js", "perfboard.stl", "openscad.js", "openscad.wasm"} {
		assert.Equal(t, modelsCSP, modelAssetCSP(name), name)
	}
}

func TestModelAssets_WorkerResponseGetsWasmCSP(t *testing.T) {
	app := &App{}
	rec := serveModelAsset(app, modelassets.Version(), "openscad_worker.js")
	assert.Equal(t, modelDetailCSP, rec.Header().Get("Content-Security-Policy"))
}

func TestModelCSPPerRoute(t *testing.T) {
	mux := newModelsPageTestMux(t)
	cookie := modelsPageTestCookie(t, "alice")
	version := modelassets.Version()
	routes := []struct {
		path        string
		wantWasm    bool
		mustSucceed bool
	}{
		{"/models", false, true},
		{"/models/mux_box", true, true},
		{"/models/licences", false, true},
		{"/models/assets/" + version + "/openscad_worker.js", true, false},
		{"/models/assets/" + version + "/openscad.js", false, true},
		{"/models/assets/" + version + "/openscad.wasm", false, true},
		{"/models/assets/" + version + "/daisyui.css", false, true},
	}
	for _, tc := range routes {
		rec := modelsPageTestGet(mux, tc.path, cookie)
		if tc.mustSucceed {
			require.Equal(t, http.StatusOK, rec.Code, tc.path)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		require.NotEmpty(t, csp, tc.path)
		if tc.wantWasm {
			assert.Equal(t, modelDetailCSP, csp, tc.path)
			assert.Contains(t, csp, "'wasm-unsafe-eval'", tc.path)
		} else {
			assert.Equal(t, modelsCSP, csp, tc.path)
			assert.NotContains(t, csp, "wasm-unsafe-eval", tc.path)
		}
		for _, forbidden := range []string{"'unsafe-eval'", "http:", "https:"} {
			assert.NotContains(t, csp, forbidden, tc.path)
		}
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"), tc.path)
	}
}

func serveModelAsset(app *App, version, name string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/models/assets/"+version+"/"+name, nil)
	req.SetPathValue("version", version)
	req.SetPathValue("name", name)
	rec := httptest.NewRecorder()
	app.handleModelAsset(rec, req)
	return rec
}

func TestModelAssets_ServedWithHeadersAndBytes(t *testing.T) {
	app := &App{}
	version := modelassets.Version()
	for _, asset := range modelassets.All() {
		rec := serveModelAsset(app, version, asset.Name)
		require.Equal(t, http.StatusOK, rec.Code, asset.Name)
		assert.Equal(t, asset.Data, rec.Body.Bytes(), asset.Name)
		assert.Equal(t, asset.ContentType, rec.Header().Get("Content-Type"), asset.Name)
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"), asset.Name)
		assert.Equal(t, modelAssetCSP(asset.Name), rec.Header().Get("Content-Security-Policy"), asset.Name)
		assert.Equal(t, "private, max-age=31536000, immutable", rec.Header().Get("Cache-Control"), asset.Name)
		assert.Equal(t, rec.Body.Len(), mustAtoi(t, rec.Header().Get("Content-Length")), asset.Name)
		if asset.ContentType == "model/stl" {
			assert.Equal(t, `attachment; filename="leaflab-`+asset.Name+`"`, rec.Header().Get("Content-Disposition"), asset.Name)
		} else {
			assert.Empty(t, rec.Header().Get("Content-Disposition"), asset.Name)
		}
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	var n int
	for _, r := range s {
		if r < '0' || r > '9' {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func TestModelAssets_StaleVersionAndUnknownNameRejected(t *testing.T) {
	app := &App{}
	staleVersion := "0000000000000000"
	require.NotEqual(t, modelassets.Version(), staleVersion)

	stale := serveModelAsset(app, staleVersion, "daisyui.css")
	assert.Equal(t, http.StatusNotFound, stale.Code)
	assert.Equal(t, "no-store", stale.Header().Get("Cache-Control"))
	assert.Equal(t, modelsCSP, stale.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "nosniff", stale.Header().Get("X-Content-Type-Options"))
	assert.Empty(t, stale.Header().Get("Content-Disposition"))
	assert.Contains(t, stale.Body.String(), "LeafLab was updated, reload the page")
	var daisy []byte
	for _, asset := range modelassets.All() {
		if asset.Name == "daisyui.css" {
			daisy = asset.Data
		}
	}
	require.NotEmpty(t, daisy)
	assert.NotEqual(t, string(daisy), stale.Body.String(), "stale version must never fall back to current bytes")

	unknown := serveModelAsset(app, modelassets.Version(), "missing.js")
	assert.Equal(t, http.StatusNotFound, unknown.Code)
	assert.Equal(t, "no-store", unknown.Header().Get("Cache-Control"))
	assert.Contains(t, unknown.Body.String(), "LeafLab was updated, reload the page")

	unknownSTL := serveModelAsset(app, modelassets.Version(), "missing.stl")
	assert.Equal(t, http.StatusNotFound, unknownSTL.Code)
	assert.Equal(t, "no-store", unknownSTL.Header().Get("Cache-Control"))
}

func TestModelAsset_SlowReaderReceivesLargestSTL(t *testing.T) {
	app := &App{}
	var largest modelassets.Asset
	for _, asset := range modelassets.All() {
		if strings.HasSuffix(asset.Name, ".stl") && len(asset.Data) > len(largest.Data) {
			largest = asset
		}
	}
	require.Equal(t, "perfboard.stl", largest.Name)
	require.Greater(t, len(largest.Data), 1<<20)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /models/assets/{version}/{name}", app.handleModelAsset)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &http.Server{Handler: mux, WriteTimeout: 100 * time.Millisecond}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + modelassets.URL(largest.Name))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// Read slowly enough that the body transfer outlasts the server's
	// WriteTimeout; the handler must keep the connection alive.
	var got []byte
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		got = append(got, buf[:n]...)
		if readErr == io.EOF {
			break
		}
		require.NoError(t, readErr)
		time.Sleep(2 * time.Millisecond)
	}
	assert.Equal(t, largest.Data, got)
}

func TestModelAsset_SlowReaderReceivesEngineWasm(t *testing.T) {
	app := &App{}
	var wasm modelassets.Asset
	for _, asset := range modelassets.All() {
		if asset.Name == "openscad.wasm" {
			wasm = asset
		}
	}
	require.Equal(t, "openscad.wasm", wasm.Name)
	require.Greater(t, len(wasm.Data), 1<<20)
	assert.Equal(t, "application/wasm", wasm.ContentType)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /models/assets/{version}/{name}", app.handleModelAsset)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &http.Server{Handler: mux, WriteTimeout: 100 * time.Millisecond}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + modelassets.URL(wasm.Name))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var got []byte
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		got = append(got, buf[:n]...)
		if readErr == io.EOF {
			break
		}
		require.NoError(t, readErr)
		time.Sleep(2 * time.Millisecond)
	}
	assert.Equal(t, wasm.Data, got)
}

func TestModelAssetsRoute_UnauthenticatedRefused(t *testing.T) {
	mux := browserFlashMuxWithOIDC(t)
	for _, name := range []string{"daisyui.css", "theme.js", "perfboard.stl"} {
		asset, ok := modelassets.Lookup(modelassets.Version(), name)
		require.True(t, ok, name)
		path := modelassets.URL(name)
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusSeeOther, rec.Code, path)
		assert.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/auth/login"), path)
		assert.NotContains(t, rec.Body.String(), "data-htmxui-theme-storage-key", path)
		assert.NotEqual(t, string(asset.Data), rec.Body.String(), path)
		prefix := asset.Data
		if len(prefix) > 64 {
			prefix = prefix[:64]
		}
		assert.False(t, strings.Contains(rec.Body.String(), string(prefix)), "%s: response leaked asset bytes", path)
		assert.Less(t, rec.Body.Len(), 1024, path)
	}
}

func TestModelAssetsRoute_SignedInServesIdenticalBytes(t *testing.T) {
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "model-assets-route-test-secret",
		SessionName:   "leaflab-ui-model-assets-route-test",
	})
	require.NoError(t, err)
	app := &App{config: &Config{AuthMode: "none"}, auth: authn}
	mux := http.NewServeMux()
	app.setupRoutes(mux)

	for _, asset := range modelassets.All() {
		req := httptest.NewRequest(http.MethodGet, modelassets.URL(asset.Name), nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, asset.Name)
		assert.Equal(t, asset.Data, rec.Body.Bytes(), asset.Name)
		assert.Equal(t, asset.ContentType, rec.Header().Get("Content-Type"), asset.Name)
		assert.Equal(t, modelAssetCSP(asset.Name), rec.Header().Get("Content-Security-Policy"), asset.Name)
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"), asset.Name)
		if strings.HasSuffix(asset.Name, ".stl") {
			assert.Equal(t, `attachment; filename="leaflab-`+asset.Name+`"`, rec.Header().Get("Content-Disposition"), asset.Name)
		}
	}

	staleReq := httptest.NewRequest(http.MethodGet, "/models/assets/outdated/daisyui.css", nil)
	staleRec := httptest.NewRecorder()
	mux.ServeHTTP(staleRec, staleReq)
	assert.Equal(t, http.StatusNotFound, staleRec.Code)
	assert.Equal(t, "no-store", staleRec.Header().Get("Cache-Control"))
}
