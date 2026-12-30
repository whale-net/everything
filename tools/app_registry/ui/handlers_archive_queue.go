package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	temporallib "github.com/whale-net/everything/libs/go/temporal"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/components"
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
	if app == nil || app.archiveRunCheck == nil {
		return temporallib.ActiveRunStatus{}, nil
	}
	return app.archiveRunCheck(ctx)
}

func (app *App) archiveQueueArtifactClient() pb.ArtifactRegistryClient {
	if app == nil || app.registry == nil {
		return nil
	}
	return app.registry.Artifact
}

func archiveQueueTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

func archiveQueueFilterFromRequest(r *http.Request) viewdata.ArchiveQueueFilter {
	search := strings.TrimSpace(r.FormValue("q"))
	if search == "" {
		search = strings.TrimSpace(r.FormValue("search"))
	}
	return viewdata.ArchiveQueueFilter{
		Search:           search,
		IncludePreserved: archiveQueueTruthy(r.FormValue("include_preserved")),
		PlanID:           strings.TrimSpace(r.FormValue("plan_id")),
	}
}

func archiveQueueIDList(r *http.Request, keys ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, key := range keys {
		for _, raw := range r.Form[key] {
			for _, part := range strings.Split(raw, ",") {
				id := strings.TrimSpace(part)
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

func archiveQueueRedirectURL(filter viewdata.ArchiveQueueFilter) string {
	values := url.Values{}
	if filter.Search != "" {
		values.Set("q", filter.Search)
	}
	if filter.IncludePreserved {
		values.Set("include_preserved", "true")
	}
	if filter.PlanID != "" {
		values.Set("plan_id", filter.PlanID)
	}
	if len(values) == 0 {
		return "/archive-queue"
	}
	return "/archive-queue?" + values.Encode()
}

func archivePlanPending(status string) bool {
	return strings.ToLower(strings.TrimSpace(status)) != "completed"
}

func archiveCandidateMatchesSearch(c *pb.ArchiveCandidate, plan *pb.ArchivePlan, query string) bool {
	if query == "" {
		return true
	}
	fields := []string{
		c.GetArchiveCandidateId(), c.GetArchivePlanId(), c.GetArtifactId(),
		c.GetOwnerId(), c.GetOwnerFullName(), c.GetVersion(), c.GetStorageBackend(),
		c.GetTargetReference(), c.GetReason(), c.GetKind().String(),
		plan.GetArchivePlanId(), plan.GetTriggerKind(), plan.GetTriggeredBy(), plan.GetStatus(),
	}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

func (app *App) loadArchiveQueueRows(ctx context.Context, filter viewdata.ArchiveQueueFilter) ([]viewdata.ArchiveQueueRow, []*pb.ArchivePlan, error) {
	client := app.archiveQueueArtifactClient()
	if client == nil {
		return nil, nil, errors.New("artifact registry client is not configured")
	}
	plansResp, err := client.ListArchivePlans(ctx, &pb.ListArchivePlansRequest{
		Page: &pb.PageRequest{PageSize: 100},
	})
	if err != nil {
		return nil, nil, err
	}
	plans := plansResp.GetPlans()
	query := strings.ToLower(strings.TrimSpace(filter.Search))
	var rows []viewdata.ArchiveQueueRow
	var pendingPlans []*pb.ArchivePlan

	for _, plan := range plans {
		if plan == nil || !archivePlanPending(plan.GetStatus()) {
			continue
		}
		pendingPlans = append(pendingPlans, plan)
		if filter.PlanID != "" && plan.GetArchivePlanId() != filter.PlanID {
			continue
		}
		planResp, err := client.GetArchivePlan(ctx, &pb.GetArchivePlanRequest{ArchivePlanId: plan.GetArchivePlanId()})
		if err != nil {
			return rows, pendingPlans, err
		}
		rowPlan := planResp.GetPlan()
		if rowPlan == nil {
			rowPlan = plan
		}
		for _, candidate := range planResp.GetCandidates() {
			if candidate == nil {
				continue
			}
			if candidate.GetPreserved() && !filter.IncludePreserved {
				continue
			}
			if !archiveCandidateMatchesSearch(candidate, rowPlan, query) {
				continue
			}
			rows = append(rows, viewdata.ArchiveQueueRow{Candidate: candidate, Plan: rowPlan})
		}
	}
	return rows, pendingPlans, nil
}

func archiveLockoutView(status temporallib.ActiveRunStatus) (active bool, summary, startedAt string) {
	if !status.Active {
		return false, "", ""
	}
	summary = "Archive run in progress"
	if status.Run != nil {
		switch {
		case status.Run.WorkflowID != "" && status.Run.RunID != "":
			summary = fmt.Sprintf("Archive run in progress (workflow %s, run %s)", status.Run.WorkflowID, status.Run.RunID)
		case status.Run.WorkflowID != "":
			summary = fmt.Sprintf("Archive run in progress (workflow %s)", status.Run.WorkflowID)
		}
		if !status.Run.StartTime.IsZero() {
			startedAt = status.Run.StartTime.UTC().Format(time.RFC3339)
		}
	}
	return true, summary, startedAt
}

func (app *App) buildArchiveQueueData(ctx context.Context, user *htmxauth.UserInfo, filter viewdata.ArchiveQueueFilter, selectedIDs []string) viewdata.ArchiveQueueData {
	data := viewdata.ArchiveQueueData{
		Filter:      filter,
		CanManage:   components.Gate(user, components.RoleAdmin).Allowed,
		SelectedIDs: selectedIDs,
	}
	rows, plans, err := app.loadArchiveQueueRows(ctx, filter)
	if err != nil {
		log.Printf("loadArchiveQueueRows failed: %v", err)
		data.ErrMsg = grpcErrorMessage(err)
	}
	data.Rows = rows
	data.Plans = plans

	status, runErr := app.archiveRunLockout(ctx)
	if runErr != nil {
		log.Printf("archiveRunLockout failed: %v", runErr)
		if data.ErrMsg == "" {
			data.ErrMsg = "Failed to check active archive run: " + runErr.Error()
		}
	} else {
		data.RunLockoutActive, data.RunLockoutStatus, data.RunLockoutStartedAt = archiveLockoutView(status)
	}
	return data
}

func (app *App) openArchiveQueueUnpreserve(ctx context.Context, data *viewdata.ArchiveQueueData, candidateID string) {
	if candidateID == "" {
		return
	}
	var row *viewdata.ArchiveQueueRow
	for i := range data.Rows {
		if data.Rows[i].Candidate.GetArchiveCandidateId() == candidateID {
			row = &data.Rows[i]
			break
		}
	}
	if row == nil {
		rows, _, err := app.loadArchiveQueueRows(ctx, viewdata.ArchiveQueueFilter{IncludePreserved: true})
		if err != nil {
			log.Printf("loadArchiveQueueRows(unpreserve lookup) failed: %v", err)
		}
		for i := range rows {
			if rows[i].Candidate.GetArchiveCandidateId() == candidateID {
				row = &rows[i]
				break
			}
		}
	}
	if row == nil {
		if data.ErrMsg == "" {
			data.ErrMsg = "Archive candidate not found: " + candidateID
		}
		return
	}
	data.UnpreserveCandidateID = row.Candidate.GetArchiveCandidateId()
	data.UnpreserveArtifactID = row.Candidate.GetArtifactId()
	data.UnpreserveConfirmOpen = true
}

func (app *App) resolveArchiveCandidateArtifact(ctx context.Context, candidateID string) string {
	rows, _, err := app.loadArchiveQueueRows(ctx, viewdata.ArchiveQueueFilter{IncludePreserved: true})
	if err != nil {
		log.Printf("loadArchiveQueueRows(artifact lookup) failed: %v", err)
		return ""
	}
	for _, row := range rows {
		if row.Candidate.GetArchiveCandidateId() == candidateID {
			return row.Candidate.GetArtifactId()
		}
	}
	return ""
}

func (app *App) resolveArchiveCandidatePlan(ctx context.Context, candidateIDs []string) (string, error) {
	rows, _, err := app.loadArchiveQueueRows(ctx, viewdata.ArchiveQueueFilter{IncludePreserved: true})
	if err != nil {
		return "", err
	}
	byCandidate := make(map[string]string, len(rows))
	for _, row := range rows {
		byCandidate[row.Candidate.GetArchiveCandidateId()] = row.Candidate.GetArchivePlanId()
		if byCandidate[row.Candidate.GetArchiveCandidateId()] == "" && row.Plan != nil {
			byCandidate[row.Candidate.GetArchiveCandidateId()] = row.Plan.GetArchivePlanId()
		}
	}
	var planID string
	for _, id := range candidateIDs {
		candPlan := byCandidate[id]
		if candPlan == "" {
			return "", fmt.Errorf("archive candidate %s not found in accumulated plans", id)
		}
		if planID == "" {
			planID = candPlan
		} else if planID != candPlan {
			return "", errors.New("selected candidates span multiple archive plans; filter to a single plan before approving deletion")
		}
	}
	return planID, nil
}

func (app *App) renderArchiveQueuePage(w http.ResponseWriter, r *http.Request, user *htmxauth.UserInfo, data viewdata.ArchiveQueueData) {
	if err := RenderTempl(w, r, "Archive Queue", pages.ArchiveQueue(user, data)); err != nil {
		log.Printf("Failed to render archive queue: %v", err)
		http.Error(w, "Failed to render page", http.StatusInternalServerError)
	}
}

func (app *App) renderArchiveQueueError(w http.ResponseWriter, r *http.Request, user *htmxauth.UserInfo, filter viewdata.ArchiveQueueFilter, selectedIDs []string, msg string) {
	data := app.buildArchiveQueueData(r.Context(), user, filter, selectedIDs)
	if data.ErrMsg == "" {
		data.ErrMsg = msg
	} else if msg != "" {
		data.ErrMsg = msg + " (" + data.ErrMsg + ")"
	}
	app.renderArchiveQueuePage(w, r, user, data)
}

// handleArchiveQueue renders the admin archive queue (FR-12, FR-13, FR-15).
func (app *App) handleArchiveQueue(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid query parameters", http.StatusBadRequest)
		return
	}
	filter := archiveQueueFilterFromRequest(r)
	selected := archiveQueueIDList(r, "selected")
	data := app.buildArchiveQueueData(r.Context(), user, filter, selected)
	if candidateID := strings.TrimSpace(r.FormValue("unpreserve")); candidateID != "" {
		app.openArchiveQueueUnpreserve(r.Context(), &data, candidateID)
	}
	app.renderArchiveQueuePage(w, r, user, data)
}

// handleArchiveQueuePreserve handles bulk preserve from the queue (FR-12).
func (app *App) handleArchiveQueuePreserve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form payload", http.StatusBadRequest)
		return
	}
	user := htmxauth.GetUser(r.Context())
	filter := archiveQueueFilterFromRequest(r)
	selected := archiveQueueIDList(r, "candidate_id", "artifact_id")
	artifactIDs := archiveQueueIDList(r, "artifact_id", "artifact_ids")
	candidateIDs := archiveQueueIDList(r, "candidate_id", "candidate_ids")

	if archiveQueueTruthy(r.FormValue("select_all")) {
		rows, _, err := app.loadArchiveQueueRows(r.Context(), filter)
		if err != nil {
			log.Printf("loadArchiveQueueRows(preserve select-all) failed: %v", err)
			app.renderArchiveQueueError(w, r, user, filter, selected, grpcErrorMessage(err))
			return
		}
		seen := map[string]bool{}
		for _, row := range rows {
			artifactID := row.Candidate.GetArtifactId()
			if artifactID != "" && !seen[artifactID] {
				seen[artifactID] = true
				artifactIDs = append(artifactIDs, artifactID)
			}
			if id := row.Candidate.GetArchiveCandidateId(); id != "" {
				selected = append(selected, id)
			}
		}
	}
	if len(artifactIDs) == 0 && len(candidateIDs) > 0 {
		rows, _, err := app.loadArchiveQueueRows(r.Context(), viewdata.ArchiveQueueFilter{IncludePreserved: true})
		if err != nil {
			log.Printf("loadArchiveQueueRows(preserve lookup) failed: %v", err)
			app.renderArchiveQueueError(w, r, user, filter, selected, grpcErrorMessage(err))
			return
		}
		byCandidate := make(map[string]string, len(rows))
		for _, row := range rows {
			byCandidate[row.Candidate.GetArchiveCandidateId()] = row.Candidate.GetArtifactId()
		}
		seen := map[string]bool{}
		for _, id := range candidateIDs {
			artifactID := byCandidate[id]
			if artifactID == "" {
				app.renderArchiveQueueError(w, r, user, filter, selected, "Archive candidate not found: "+id)
				return
			}
			if !seen[artifactID] {
				seen[artifactID] = true
				artifactIDs = append(artifactIDs, artifactID)
			}
		}
	}
	if len(artifactIDs) == 0 {
		app.renderArchiveQueueError(w, r, user, filter, selected, "Select at least one candidate to preserve.")
		return
	}

	client := app.archiveQueueArtifactClient()
	if client == nil {
		app.renderArchiveQueueError(w, r, user, filter, selected, "Artifact registry client is not configured.")
		return
	}
	_, err := client.PreserveArtifacts(r.Context(), &pb.PreserveArtifactsRequest{
		ArtifactIds: artifactIDs,
		Reason:      strings.TrimSpace(r.FormValue("reason")),
	})
	if err != nil {
		log.Printf("PreserveArtifacts failed: %v", err)
		app.renderArchiveQueueError(w, r, user, filter, selected, grpcErrorMessage(err))
		return
	}
	http.Redirect(w, r, archiveQueueRedirectURL(filter), http.StatusSeeOther)
}

// handleArchiveQueueUnpreserve handles the danger-zone unpreserve action (FR-12).
func (app *App) handleArchiveQueueUnpreserve(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form payload", http.StatusBadRequest)
		return
	}
	filter := archiveQueueFilterFromRequest(r)

	if r.Method == http.MethodGet {
		data := app.buildArchiveQueueData(r.Context(), user, filter, nil)
		candidateID := strings.TrimSpace(r.FormValue("candidate_id"))
		artifactID := strings.TrimSpace(r.FormValue("artifact_id"))
		if candidateID != "" {
			app.openArchiveQueueUnpreserve(r.Context(), &data, candidateID)
		}
		if !data.UnpreserveConfirmOpen && artifactID != "" {
			data.UnpreserveArtifactID = artifactID
			data.UnpreserveConfirmOpen = true
		}
		if !data.UnpreserveConfirmOpen {
			http.Error(w, "missing 'candidate_id' query parameter", http.StatusBadRequest)
			return
		}
		app.renderArchiveQueuePage(w, r, user, data)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	candidateID := strings.TrimSpace(r.FormValue("candidate_id"))
	artifactID := strings.TrimSpace(r.FormValue("artifact_id"))
	reason := strings.TrimSpace(r.FormValue("reason"))
	confirmed := archiveQueueTruthy(r.FormValue("confirm")) || archiveQueueTruthy(r.FormValue("acknowledge")) || archiveQueueTruthy(r.FormValue("unpreserve_ack"))
	selected := archiveQueueIDList(r, "candidate_id")

	renderOpen := func(msg string) {
		data := app.buildArchiveQueueData(r.Context(), user, filter, selected)
		if candidateID != "" {
			app.openArchiveQueueUnpreserve(r.Context(), &data, candidateID)
		}
		data.UnpreserveCandidateID = candidateID
		data.UnpreserveArtifactID = artifactID
		data.UnpreserveReason = reason
		data.UnpreserveConfirmOpen = true
		if data.ErrMsg == "" {
			data.ErrMsg = msg
		} else if msg != "" {
			data.ErrMsg = msg + " (" + data.ErrMsg + ")"
		}
		app.renderArchiveQueuePage(w, r, user, data)
	}

	if !confirmed {
		renderOpen("Unpreserve requires explicit confirmation before lifting preservation.")
		return
	}
	if reason == "" {
		renderOpen("A reason is required for the unpreserve audit trail.")
		return
	}
	if artifactID == "" && candidateID != "" {
		artifactID = app.resolveArchiveCandidateArtifact(r.Context(), candidateID)
	}
	if artifactID == "" {
		renderOpen("Missing artifact id for unpreserve.")
		return
	}
	client := app.archiveQueueArtifactClient()
	if client == nil {
		renderOpen("Artifact registry client is not configured.")
		return
	}
	if _, err := client.UnpreserveArtifact(r.Context(), &pb.UnpreserveArtifactRequest{
		ArtifactId: artifactID,
		Reason:     reason,
	}); err != nil {
		log.Printf("UnpreserveArtifact failed: %v", err)
		renderOpen(grpcErrorMessage(err))
		return
	}
	http.Redirect(w, r, archiveQueueRedirectURL(filter), http.StatusSeeOther)
}

// handleArchiveQueueExecute starts archive deletion for the selection (FR-13).
func (app *App) handleArchiveQueueExecute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form payload", http.StatusBadRequest)
		return
	}
	user := htmxauth.GetUser(r.Context())
	filter := archiveQueueFilterFromRequest(r)
	selected := archiveQueueIDList(r, "candidate_id", "archive_candidate_id", "archive_candidate_ids")
	candidateIDs := archiveQueueIDList(r, "candidate_id", "candidate_ids", "archive_candidate_id", "archive_candidate_ids")
	planID := strings.TrimSpace(r.FormValue("plan_id"))
	if planID == "" {
		planID = filter.PlanID
	}

	status, runErr := app.archiveRunLockout(r.Context())
	if runErr != nil {
		log.Printf("archiveRunLockout failed before execute: %v", runErr)
		app.renderArchiveQueueError(w, r, user, filter, selected, "Failed to check active archive run: "+runErr.Error())
		return
	}
	if status.Active {
		data := app.buildArchiveQueueData(r.Context(), user, filter, selected)
		data.RunLockoutActive, data.RunLockoutStatus, data.RunLockoutStartedAt = archiveLockoutView(status)
		if data.ErrMsg == "" {
			data.ErrMsg = "Blocked: archive execution is already running; wait for the active run to complete."
		}
		app.renderArchiveQueuePage(w, r, user, data)
		return
	}

	if archiveQueueTruthy(r.FormValue("select_all")) {
		rows, _, err := app.loadArchiveQueueRows(r.Context(), filter)
		if err != nil {
			log.Printf("loadArchiveQueueRows(execute select-all) failed: %v", err)
			app.renderArchiveQueueError(w, r, user, filter, selected, grpcErrorMessage(err))
			return
		}
		seen := map[string]bool{}
		rowPlanIDs := map[string]bool{}
		for _, row := range rows {
			id := row.Candidate.GetArchiveCandidateId()
			if id != "" && !seen[id] {
				seen[id] = true
				candidateIDs = append(candidateIDs, id)
				selected = append(selected, id)
			}
			rowPlanID := row.Candidate.GetArchivePlanId()
			if rowPlanID == "" && row.Plan != nil {
				rowPlanID = row.Plan.GetArchivePlanId()
			}
			if rowPlanID != "" {
				rowPlanIDs[rowPlanID] = true
			}
		}
		if planID == "" && len(rowPlanIDs) == 1 {
			for id := range rowPlanIDs {
				planID = id
			}
		}
		if planID == "" && len(rowPlanIDs) > 1 {
			app.renderArchiveQueueError(w, r, user, filter, selected, "Select-all spans multiple archive plans; filter to one plan before approving deletion.")
			return
		}
	}
	if len(candidateIDs) == 0 {
		app.renderArchiveQueueError(w, r, user, filter, selected, "Select at least one candidate to approve for deletion.")
		return
	}
	if planID == "" {
		resolved, err := app.resolveArchiveCandidatePlan(r.Context(), candidateIDs)
		if err != nil {
			app.renderArchiveQueueError(w, r, user, filter, selected, err.Error())
			return
		}
		planID = resolved
	}
	if planID == "" {
		app.renderArchiveQueueError(w, r, user, filter, selected, "Unable to determine the archive plan for the selected candidates.")
		return
	}

	client := app.archiveQueueArtifactClient()
	if client == nil {
		app.renderArchiveQueueError(w, r, user, filter, selected, "Artifact registry client is not configured.")
		return
	}
	if _, err := client.ExecuteArchivePlan(r.Context(), &pb.ExecuteArchivePlanRequest{
		ArchivePlanId:       planID,
		ArchiveCandidateIds: candidateIDs,
	}); err != nil {
		log.Printf("ExecuteArchivePlan failed: %v", err)
		app.renderArchiveQueueError(w, r, user, filter, selected, grpcErrorMessage(err))
		return
	}
	http.Redirect(w, r, archiveQueueRedirectURL(filter), http.StatusSeeOther)
}
