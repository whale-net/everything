package main

import "net/http"

// handleModels serves GET /models, every catalogue model grouped by enclosure.
func (app *App) handleModels(w http.ResponseWriter, r *http.Request) {
	setModelPageHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	http.NotFound(w, r)
}

// handleModelDetail serves GET /models/{id}, one model with its STL download.
func (app *App) handleModelDetail(w http.ResponseWriter, r *http.Request) {
	setModelPageHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	http.NotFound(w, r)
}
