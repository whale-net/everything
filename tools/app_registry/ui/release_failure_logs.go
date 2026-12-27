package main

import (
	"context"
	"log"
	"net/http"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/pages"
)

// fetchReleaseFailureLogs is the release run page's single call to the
// registry's failure-logs read; the MCP failure-logs tool reads the same RPC,
// so the page and the tool always show the same values.
func fetchReleaseFailureLogs(ctx context.Context, registry *RegistryClient, releaseRunID string) (*pb.GetReleaseFailureLogsResponse, error) {
	return registry.Release.GetReleaseFailureLogs(ctx, &pb.GetReleaseFailureLogsRequest{ReleaseRunId: releaseRunID})
}

// handleReleaseFailureLogs serves the release run page's lazily loaded
// failure-log fragment. An RPC error degrades only this block: it still
// renders 200 with an inline warning so the swap never breaks the page.
func (app *App) handleReleaseFailureLogs(w http.ResponseWriter, r *http.Request) {
	releaseRunID := r.PathValue("id")
	if releaseRunID == "" {
		http.Error(w, "missing release run id", http.StatusBadRequest)
		return
	}

	s := pages.ReleaseFailureLogsViewState{ReleaseRunID: releaseRunID}
	resp, err := fetchReleaseFailureLogs(r.Context(), app.registry, releaseRunID)
	if err != nil {
		log.Printf("WARNING: GetReleaseFailureLogs(%q) failed: %v", releaseRunID, err)
		s.LoadErr = grpcErrorMessage(err)
	} else {
		s.Failures = resp.GetFailures()
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	component := pages.ReleaseFailureLogs(s)
	if r.URL.Query().Get(pages.ReleaseFailureLogsCardParam) != "" {
		component = pages.ReleaseFailureLogsCard(s)
	}
	if renderErr := component.Render(r.Context(), w); renderErr != nil {
		log.Printf("ERROR: render release failure logs fragment: %v", renderErr)
	}
}
