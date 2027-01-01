package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/whale-net/everything/leaflab/ui/modelassets"
)

// modelsCSP locks every /models response to LeafLab's own origin.
const modelsCSP = "default-src 'self'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self' data: blob:"

// modelDetailCSP is modelsCSP plus WebAssembly compilation, used only for a
// model's detail page and its worker script.
const modelDetailCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; connect-src 'self'; style-src 'self'; img-src 'self' data: blob:"

// modelAssetCSP selects the asset policy; a worker is governed by its own
// response headers, so only the OpenSCAD worker may compile WebAssembly.
func modelAssetCSP(name string) string {
	if name == "openscad_worker.js" {
		return modelDetailCSP
	}
	return modelsCSP
}

const modelAssetsStaleMessage = "LeafLab was updated, reload the page."

// setModelPageHeaders applies the security headers shared by /models pages
// and their assets.
func setModelPageHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", modelsCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// handleModelAsset serves GET /models/assets/{version}/{name}.
func (app *App) handleModelAsset(w http.ResponseWriter, r *http.Request) {
	setModelPageHeaders(w)
	w.Header().Set("Content-Security-Policy", modelAssetCSP(r.PathValue("name")))
	// A large default STL can outlast the server-wide WriteTimeout on a slow
	// link; clear the per-connection deadline for this response.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		app.log().Warn("failed to clear write deadline for model asset", "err", err)
	}

	asset, ok := modelassets.Lookup(r.PathValue("version"), r.PathValue("name"))
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(modelAssetsStaleMessage))
		return
	}

	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(asset.Data)))
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if strings.HasSuffix(asset.Name, ".stl") {
		w.Header().Set("Content-Disposition", `attachment; filename="leaflab-`+asset.Name+`"`)
	}
	_, _ = w.Write(asset.Data)
}
