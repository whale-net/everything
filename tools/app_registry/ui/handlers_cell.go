package main

import (
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/htmxauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/components"
	"github.com/whale-net/everything/tools/app_registry/ui/matrix"
	"github.com/whale-net/everything/tools/app_registry/ui/pages"
)

// handleCellPromote and handleCellRollback serve the firmware matrix cell's
// in-place panels: GET opens the panel, POST commits and swaps the result
// back into the same cell.
func (app *App) handleCellPromote(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		app.cellPromoteShow(w, r)
	case http.MethodPost:
		app.cellPromoteSubmit(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (app *App) handleCellRollback(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		app.cellRollbackShow(w, r)
	case http.MethodPost:
		app.cellRollbackSubmit(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func renderCellPanel(w http.ResponseWriter, r *http.Request, s pages.CellPanelState) {
	if err := pages.CellPanel(s).Render(r.Context(), w); err != nil {
		log.Printf("Failed to render cell panel: %v", err)
	}
}

// cellParams parses and validates owner/kind/env and the promoter gate.
// It writes the response and returns ok=false when the request can't proceed.
func (app *App) cellParams(w http.ResponseWriter, r *http.Request, mode string) (s pages.CellPanelState, kind pb.ArtifactKind, ok bool) {
	user := htmxauth.GetUser(r.Context())
	owner, kindRaw, envKey := r.FormValue("owner"), r.FormValue("kind"), r.FormValue("env")
	kind, err := promoteKindFromQuery(kindRaw)
	if owner == "" || envKey == "" || err != nil || kind != pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE {
		http.Error(w, "missing or invalid 'owner'/'kind'/'env' (kind must be firmware)", http.StatusBadRequest)
		return s, kind, false
	}
	s = pages.CellPanelState{Mode: mode, Owner: owner, Kind: kindRaw, EnvKey: envKey}
	if d := components.GateCellAction(user, components.EnvironmentPromoterRole(envKey), false); !d.Allowed {
		s.Err = d.Reason
		if s.Err == "" {
			s.Err = "Requires role: " + d.MissingRole
		}
		renderCellPanel(w, r, s)
		return s, kind, false
	}
	return s, kind, true
}

func (app *App) cellPromoteShow(w http.ResponseWriter, r *http.Request) {
	s, kind, ok := app.cellParams(w, r, "promote")
	if !ok {
		return
	}
	cands, _, _, noArtifacts, err := loadPromoteCandidates(r.Context(), app.registry, s.Owner, kind)
	if err != nil {
		s.Err = grpcErrorMessage(err)
		renderCellPanel(w, r, s)
		return
	}
	if noArtifacts {
		s.Info = "No firmware builds recorded."
		renderCellPanel(w, r, s)
		return
	}
	s.Candidates = cands
	s.SelectedArtifactID = highestFirmwareBuild(cands)
	s.IdemKey = uuid.NewString()
	s.IntentFP = promoteFingerprint(s.Owner, s.Kind, s.EnvKey, s.SelectedArtifactID, false, "")
	renderCellPanel(w, r, s)
}

func (app *App) cellPromoteSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form: "+err.Error(), http.StatusBadRequest)
		return
	}
	s, kind, ok := app.cellParams(w, r, "promote")
	if !ok {
		return
	}
	s.SelectedArtifactID = r.FormValue("artifact_id")
	s.Reason = strings.TrimSpace(r.FormValue("reason"))
	cands, _, _, _, err := loadPromoteCandidates(r.Context(), app.registry, s.Owner, kind)
	if err != nil {
		s.Err = grpcErrorMessage(err)
		renderCellPanel(w, r, s)
		return
	}
	s.Candidates = cands

	fp := promoteFingerprint(s.Owner, s.Kind, s.EnvKey, s.SelectedArtifactID, false, s.Reason)
	s.IdemKey, s.IntentFP = r.FormValue("idem_key"), fp
	if s.IdemKey == "" || r.FormValue("intent_fp") != fp {
		s.IdemKey = uuid.NewString()
	}
	if s.Reason == "" {
		s.Err = "Reason is required to promote."
		renderCellPanel(w, r, s)
		return
	}
	if s.SelectedArtifactID == "" {
		s.Err = "A build must be chosen before promoting."
		renderCellPanel(w, r, s)
		return
	}
	resp, err := app.registry.Promotion.Promote(r.Context(), &pb.PromoteRequest{
		EnvironmentKey: s.EnvKey,
		ArtifactId:     s.SelectedArtifactID,
		Reason:         s.Reason,
		IdempotencyKey: s.IdemKey,
	})
	if err != nil {
		log.Printf("Promote(cell) failed: %v", err)
		s.Err = grpcErrorMessage(err)
		renderCellPanel(w, r, s)
		return
	}
	s.Done = &pages.CellDone{
		PromotionID:     resp.GetPromotion().GetPromotionId(),
		Version:         resp.GetPromotion().GetVersion(),
		AlreadyPromoted: resp.GetAlreadyPromoted(),
		Warning:         resp.GetBelowRatchetWarning(),
	}
	renderCellPanel(w, r, s)
}

func (app *App) cellRollbackShow(w http.ResponseWriter, r *http.Request) {
	s, kind, ok := app.cellParams(w, r, "rollback")
	if !ok {
		return
	}
	app.fillCellRollback(r, &s, kind)
	if s.Err == "" && s.Info == "" {
		s.IdemKey = uuid.NewString()
		s.IntentFP = rollbackFingerprint(s.Owner, s.Kind, s.EnvKey, "")
	}
	renderCellPanel(w, r, s)
}

// fillCellRollback loads the rollback preview into the panel state, mapping
// "no history" to Info and any other failure to Err.
func (app *App) fillCellRollback(r *http.Request, s *pages.CellPanelState, kind pb.ArtifactKind) {
	rs := pages.RollbackViewState{Owner: s.Owner, Kind: s.Kind, EnvKey: s.EnvKey}
	app.loadRollbackPreview(r.Context(), &rs, s.Owner, kind, s.EnvKey)
	switch {
	case rs.NoHistory:
		s.Info = "Nothing to roll back to: " + rs.NoHistoryReason
	case rs.LoadErr != "":
		s.Err = rs.LoadErr
	default:
		s.Target = rs.Target
		s.BelowRatchet = rs.BelowRatchet
		s.RatchetBuild = rs.RatchetBuild
	}
}

func (app *App) cellRollbackSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form: "+err.Error(), http.StatusBadRequest)
		return
	}
	s, kind, ok := app.cellParams(w, r, "rollback")
	if !ok {
		return
	}
	s.Reason = strings.TrimSpace(r.FormValue("reason"))
	s.AckAntiRollback = r.FormValue("acknowledge_anti_rollback") == "true"
	app.fillCellRollback(r, &s, kind)
	if s.Err != "" || s.Info != "" {
		renderCellPanel(w, r, s)
		return
	}
	fp := rollbackFingerprint(s.Owner, s.Kind, s.EnvKey, s.Reason)
	s.IdemKey, s.IntentFP = r.FormValue("idem_key"), fp
	if s.IdemKey == "" || r.FormValue("intent_fp") != fp {
		s.IdemKey = uuid.NewString()
	}
	if s.Reason == "" {
		s.Err = "Reason is required to roll back."
		renderCellPanel(w, r, s)
		return
	}
	if s.BelowRatchet && !s.AckAntiRollback {
		s.Err = fmt.Sprintf("This rolls prod below the anti-rollback ratchet (build %d). Tick the acknowledgement to proceed.", s.RatchetBuild)
		renderCellPanel(w, r, s)
		return
	}
	resp, err := app.registry.Promotion.Rollback(r.Context(), &pb.RollbackRequest{
		EnvironmentKey:          s.EnvKey,
		OwnerFullName:           s.Owner,
		Kind:                    kind,
		Reason:                  s.Reason,
		IdempotencyKey:          s.IdemKey,
		AcknowledgeAntiRollback: s.BelowRatchet && s.AckAntiRollback,
	})
	if err != nil {
		log.Printf("Rollback(cell) failed: %v", err)
		s.Err = grpcErrorMessage(err)
		renderCellPanel(w, r, s)
		return
	}
	s.Done = &pages.CellDone{
		PromotionID: resp.GetPromotion().GetPromotionId(),
		Version:     resp.GetPromotion().GetVersion(),
	}
	renderCellPanel(w, r, s)
}


// highestFirmwareBuild picks the candidate with the highest "b<N>" build
// number, falling back to the first when none parse.
func highestFirmwareBuild(cands []*pb.Artifact) string {
	if len(cands) == 0 {
		return ""
	}
	best, bestN := cands[0], int64(-1)
	for _, c := range cands {
		if n, ok := matrix.FirmwareBuild(c.GetVersion()); ok && n > bestN {
			best, bestN = c, n
		}
	}
	return best.GetArtifactId()
}
