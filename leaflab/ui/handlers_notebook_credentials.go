package main

import (
	"net/http"

	"github.com/whale-net/everything/leaflab/ui/pages"
)

// notebookCredentialNameMax matches the input's maxlength on the notebooks page.
const notebookCredentialNameMax = 64

func (app *App) handleNotebookCredentials(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

func (app *App) handleCreateNotebookCredential(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

func (app *App) handleRevokeNotebookCredential(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

func (app *App) renderNotebookCredentials(w http.ResponseWriter, r *http.Request, d pages.NotebookCredentialsData) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}
