package main

import (
	"log"
	"net/http"
	"strings"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

// handleShellSearch serves GET /shell/search?q=: the top bar's jump results.
func (app *App) handleShellSearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	var results []components.JumpResult // filled in by the search implementation
	w.Header().Set("Content-Type", "text/html")
	if err := components.JumpResults(query, results).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering jump results: %v", err)
	}
}

// handleShellStatus serves GET /shell/status: top-bar counts plus
// out-of-band sidebar badges.
func (app *App) handleShellStatus(w http.ResponseWriter, r *http.Request) {
	var status components.ShellStatus // filled in by the counts implementation
	w.Header().Set("Content-Type", "text/html")
	if err := components.ShellStatusFragment(status).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering shell status: %v", err)
	}
}
