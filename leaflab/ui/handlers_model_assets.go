package main

import "net/http"

// modelsCSP locks every /models response to LeafLab's own origin.
const modelsCSP = "default-src 'self'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self' data: blob:"

// setModelPageHeaders applies the security headers shared by /models pages
// and their assets.
func setModelPageHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", modelsCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// handleModelAsset serves GET /models/assets/{version}/{name}.
func (app *App) handleModelAsset(w http.ResponseWriter, r *http.Request) {
	setModelPageHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	http.NotFound(w, r)
}
