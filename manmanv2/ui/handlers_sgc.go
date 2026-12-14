package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// handleSGCUpdatePorts saves a deployment's whole port-binding set from the
// Deployment page Settings tab editor.
func (app *App) handleSGCUpdatePorts(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid SGC ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	portBindings, err := parsePortBindingsJSON(r.FormValue("port_bindings_json"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	_, err = app.grpc.UpdateServerGameConfig(ctx, &manmanpb.UpdateServerGameConfigRequest{
		ServerGameConfigId: sgcID,
		PortBindings:       portBindings,
		UpdatePaths:        []string{"port_bindings"},
	})
	if err != nil {
		log.Printf("Error updating port bindings for SGC %d: %v", sgcID, err)
		http.Error(w, "Failed to update port bindings", http.StatusInternalServerError)
		return
	}

	redirectURL := fmt.Sprintf("/deployments/%d?tab=settings", sgcID)
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
		return
	}

	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

// deploymentConsoleTimeout bounds one console send.
const deploymentConsoleTimeout = 10 * time.Second

// parseSGCPost checks the method and form of an /sgc/{id}/... POST.
func parseSGCPost(w http.ResponseWriter, r *http.Request, sgcIDStr string) (int64, bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return 0, false
	}
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid deployment ID.")
		return 0, false
	}
	if err := r.ParseForm(); err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid form data.")
		return 0, false
	}
	return sgcID, true
}

// liveSessionOrError resolves the deployment's live session, reporting
// "not running" (409) or a lookup failure itself.
func (app *App) liveSessionOrError(w http.ResponseWriter, r *http.Request, sgcID int64, what string) (*manmanpb.Session, bool) {
	live, err := app.getLiveSession(r.Context(), sgcID)
	if err != nil {
		log.Printf("ERROR: deployment %d: get live session: %v", sgcID, err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, what))
		return nil, false
	}
	if live == nil {
		writeHTMXError(w, r, http.StatusConflict, "The server is not running. Start it to "+what+".")
		return nil, false
	}
	return live, true
}

// handleSGCConsole is POST /sgc/{id}/console: sends one console command to
// the deployment's live session, then re-renders the empty console form
// with a toast.
func (app *App) handleSGCConsole(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	sgcID, ok := parseSGCPost(w, r, sgcIDStr)
	if !ok {
		return
	}
	command := strings.TrimRight(r.FormValue("command"), "\r\n")
	if strings.TrimSpace(command) == "" {
		writeHTMXError(w, r, http.StatusBadRequest, "Type a command to send.")
		return
	}
	live, ok := app.liveSessionOrError(w, r, sgcID, "send console commands")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), deploymentConsoleTimeout)
	defer cancel()
	if _, err := app.grpc.SendInput(ctx, live.GetSessionId(), []byte(command+"\n")); err != nil {
		log.Printf("ERROR: deployment %d: send console input to session %d: %v", sgcID, live.GetSessionId(), err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, "send the command"))
		return
	}
	if !isHTMXRequest(r) {
		http.Redirect(w, r, components.DeploymentPageURL(sgcID), http.StatusSeeOther)
		return
	}
	setToast(w, toastSuccess, "Sent: "+command)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.DeploymentConsoleForm(sgcID, true).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: render deployment %d console form: %v", sgcID, err)
	}
}

// handleSGCRunAction is POST /sgc/{id}/actions/run: runs one game command
// on the live session with its argument fields, reporting via a toast.
func (app *App) handleSGCRunAction(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	sgcID, ok := parseSGCPost(w, r, sgcIDStr)
	if !ok {
		return
	}
	actionID, err := strconv.ParseInt(r.FormValue("action_id"), 10, 64)
	if err != nil || actionID <= 0 {
		writeHTMXError(w, r, http.StatusBadRequest, "Choose a command to run.")
		return
	}
	live, ok := app.liveSessionOrError(w, r, sgcID, "run game commands")
	if !ok {
		return
	}
	inputs := map[string]string{}
	for key, values := range r.PostForm {
		if key != "action_id" && len(values) > 0 {
			inputs[key] = values[0]
		}
	}
	resp, err := app.grpc.ExecuteAction(r.Context(), live.GetSessionId(), actionID, inputs)
	if err == nil && !resp.GetSuccess() {
		msg := resp.GetErrorMessage()
		if msg == "" {
			msg = "the command failed"
		}
		writeHTMXError(w, r, http.StatusBadRequest, "Could not run the command: "+msg)
		return
	}
	if err != nil {
		log.Printf("ERROR: deployment %d: run action %d on session %d: %v", sgcID, actionID, live.GetSessionId(), err)
	}
	if !isHTMXRequest(r) && err == nil {
		http.Redirect(w, r, components.DeploymentPageURL(sgcID), http.StatusSeeOther)
		return
	}
	success := "Command sent."
	if cmd := resp.GetRenderedCommand(); cmd != "" {
		success = "Sent: " + cmd
	}
	writeActionResult(w, r, err, "run the command", success)
}
