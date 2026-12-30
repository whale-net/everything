package main

import (
	"context"
	"log"
	"net/http"

	"github.com/whale-net/everything/libs/go/htmxauth"
	temporallib "github.com/whale-net/everything/libs/go/temporal"
	"github.com/whale-net/everything/tools/app_registry/ui/pages"
	"github.com/whale-net/everything/tools/app_registry/ui/viewdata"
)

// archiveQueueExecutionWorkflowID identifies the singleton archive
// execution workflow whose activity is the run lockout (FR-15). Kept in
// sync with tools/app_registry/worker/archive.ExecutionWorkflowID.
const archiveQueueExecutionWorkflowID = "app-registry-archive-execution"

// archiveRunCheckFunc reports live Temporal archive execution run status.
type archiveRunCheckFunc func(ctx context.Context) (temporallib.ActiveRunStatus, error)

func (app *App) archiveRunLockout(ctx context.Context) (temporallib.ActiveRunStatus, error) {
	if app.archiveRunCheck == nil {
		return temporallib.ActiveRunStatus{}, nil
	}
	return app.archiveRunCheck(ctx)
}

// handleArchiveQueue renders the admin archive queue (FR-12, FR-13, FR-15).
func (app *App) handleArchiveQueue(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	if err := RenderTempl(w, r, "Archive Queue", pages.ArchiveQueue(user, viewdata.ArchiveQueueData{})); err != nil {
		log.Printf("Failed to render archive queue: %v", err)
		http.Error(w, "Failed to render page", http.StatusInternalServerError)
	}
}

// handleArchiveQueuePreserve handles bulk preserve from the queue (FR-12).
func (app *App) handleArchiveQueuePreserve(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

// handleArchiveQueueUnpreserve handles the danger-zone unpreserve action (FR-12).
func (app *App) handleArchiveQueueUnpreserve(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

// handleArchiveQueueExecute starts archive deletion for the selection (FR-13).
func (app *App) handleArchiveQueueExecute(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}
