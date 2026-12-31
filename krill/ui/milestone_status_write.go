// Container status reporting: start planned work, report in-progress work
// partially complete, or resume partially complete work from the detail rail.
// The three edges are the only status writes this surface issues; all other
// lifecycle changes stay in their own workflows.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

const (
	milestoneTabOverview = "overview"
	milestoneTabDelivery = "delivery"
	milestoneCheckStatus = "status"
)

// containerStatusAction is one reporting edge the detail rail offers.
type containerStatusAction struct {
	key   string
	label string
	from  store.MilestoneStatus
	to    store.MilestoneStatus
}

var containerStatusActions = []containerStatusAction{
	{key: "start", label: "Start work", from: store.MilestoneStatusPlanned, to: store.MilestoneStatusInProgress},
	{key: "partial", label: "Report partially complete", from: store.MilestoneStatusInProgress, to: store.MilestoneStatusPartiallyComplete},
	{key: "resume", label: "Resume work", from: store.MilestoneStatusPartiallyComplete, to: store.MilestoneStatusInProgress},
}

func containerStatusActionFor(status store.MilestoneStatus) (containerStatusAction, bool) {
	for _, a := range containerStatusActions {
		if a.from == status {
			return a, true
		}
	}
	return containerStatusAction{}, false
}

func containerStatusActionByKey(key string) (containerStatusAction, bool) {
	for _, a := range containerStatusActions {
		if a.key == key {
			return a, true
		}
	}
	return containerStatusAction{}, false
}

func containerStatusPath(productID, containerID uuid.UUID) string {
	return productHref(productID, milestonesSuffix+"/"+containerID.String()+"/status")
}

func containerStatusIntent(productID, containerID uuid.UUID, actor store.Subject) workspaceIntent {
	return workspaceIntent{
		actor:   actor,
		action:  "report-container-status",
		product: productID,
		target:  containerID.String(),
	}
}

// deliveryTabField is the hidden form value carrying the selected view.
func deliveryTabField(showDelivery bool) string {
	if showDelivery {
		return milestoneTabDelivery
	}
	return milestoneTabOverview
}

// deliveryTabSelected accepts only the two views the detail serves.
func deliveryTabSelected(tab string) (showDelivery bool, ok bool) {
	switch tab {
	case "", milestoneTabOverview:
		return false, true
	case milestoneTabDelivery:
		return true, true
	default:
		return false, false
	}
}

func deliveryDetailPath(productID, containerID uuid.UUID, showDelivery bool) string {
	path := milestoneDetailHref(productID, containerID)
	if showDelivery {
		return path + milestoneDeliveryQuery
	}
	return path
}

// deliveryCheckPath builds the read-only check URL while preserving the
// selected tab and any check-specific query (for example a shipment item).
func deliveryCheckPath(productID, containerID uuid.UUID, showDelivery bool, check string, extra url.Values) string {
	query := url.Values{}
	if showDelivery {
		query.Set("tab", milestoneTabDelivery)
	}
	if check != "" {
		query.Set("check", check)
	}
	for key, values := range extra {
		for _, value := range values {
			query.Add(key, value)
		}
	}
	path := milestoneDetailHref(productID, containerID)
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}

func detailCheckOf(r *http.Request) string {
	return r.URL.Query().Get("check")
}

// loadWorkspaceContainer resolves an in-scope product and the exact container
// from that product's fresh delivery listing. Shared by the delivery writes.
func (app *App) loadWorkspaceContainer(ctx context.Context, productID, containerID uuid.UUID) (store.Product, slice.DeliveryListing, taskContainer, error) {
	products, err := app.scopeProducts(ctx)
	if err != nil {
		return store.Product{}, slice.DeliveryListing{}, taskContainer{}, fmt.Errorf("list products: %w", err)
	}
	var product store.Product
	for _, p := range products {
		if p.ID == productID {
			product = p
			break
		}
	}
	if product.ID == uuid.Nil {
		return store.Product{}, slice.DeliveryListing{}, taskContainer{}, store.ErrNotFound
	}
	listing, err := app.spec.Delivery(ctx, product.ID, nil)
	if err != nil {
		return product, slice.DeliveryListing{}, taskContainer{}, fmt.Errorf("list product delivery: %w", err)
	}
	container, found := resolveTaskContainer(listing, containerID)
	if !found {
		return product, listing, taskContainer{}, store.ErrNotFound
	}
	return product, listing, container, nil
}

// renderDeliveryResult keeps a delivery write's response in the selected
// region for htmx and in the shell for plain form posts.
func (app *App) renderDeliveryResult(w http.ResponseWriter, r *http.Request, page pages.MilestoneDetailPage, toast string) {
	w.Header().Add("Vary", "HX-Request")
	if isHXRequest(r) {
		renderFragment(w, r, withToast(toast, pages.MilestoneDetail(page)))
		return
	}
	activePath := page.Path
	if i := strings.Index(activePath, "?"); i >= 0 {
		activePath = activePath[:i]
	}
	app.renderShell(w, r, page.Title, activePath, pages.MilestoneDetail(page))
}

// containerReportBase builds the rail's reporting view model for an operator;
// readers get no report controls.
func (app *App) containerReportBase(r *http.Request, product store.Product, c taskContainer, showDelivery bool) *pages.ContainerReport {
	if !app.canSubmitWorkspace(r) {
		return nil
	}
	report := &pages.ContainerReport{
		ContainerName: c.Name,
		CurrentStatus: string(c.Status),
		PostPath:      containerStatusPath(product.ID, c.ID),
		Tab:           deliveryTabField(showDelivery),
		CheckHref:     deliveryCheckPath(product.ID, c.ID, showDelivery, milestoneCheckStatus, nil),
	}
	if action, ok := containerStatusActionFor(c.Status); ok {
		report.Action = action.key
		report.ActionLabel = action.label
		report.SourceStatus = string(action.from)
		report.TargetStatus = string(action.to)
	}
	return report
}

// containerReadComplete says every affected figure on the rebuilt detail page
// came from a successful read, so a committed write never claims success on a
// stale or unreadable refresh.
func containerReadComplete(page pages.MilestoneDetailPage) bool {
	if page.Problem != nil || page.ID == "" {
		return false
	}
	if page.Rail.HistoryError != "" || page.Rail.TasksErrored() || page.Rail.UnshippedError != "" {
		return false
	}
	if page.Delivery != nil && page.Delivery.Error != "" {
		return false
	}
	return true
}

// prepareContainerReport issues or suppresses the one-shot form token from the
// shared workspace submission guard, preserving a draft note after a check.
func (app *App) prepareContainerReport(r *http.Request, page *pages.MilestoneDetailPage, intent workspaceIntent, before workspaceAttempt, checked bool) {
	report := page.Report
	if report == nil {
		return
	}
	fresh := containerReadComplete(*page)
	_, hasAction := containerStatusActionByKey(report.Action)
	eligible := fresh && hasAction

	token, result := app.workspaceForm(intent, before, checked, fresh, eligible)
	report.Token = token
	report.CanSubmit = token != ""
	if result == workspaceReady && checked && before.draft != nil && report.CanSubmit {
		report.Note = before.draft.Get("note")
	}

	report.CheckPath = ""
	switch result {
	case workspacePending, workspaceRefusedUnrefreshed, workspaceUnknown, workspaceCommittedUnrefreshed, workspaceStale:
		report.Feedback = containerRecoveryFeedback(result)
		report.CheckPath = report.CheckHref
	default:
		if checked && fresh {
			if hasAction {
				report.Feedback = "Container checked. Review its current status before deciding whether to send a report."
			} else {
				report.Feedback = "Container checked. No report action is available from its current status."
			}
		} else if !fresh {
			report.Feedback = "This container could not be fully read. Check this container before reporting a status."
			report.CheckPath = report.CheckHref
		}
	}
}

func containerRecoveryFeedback(result workspaceResult) string {
	switch result {
	case workspacePending:
		return "A status report is still being sent. Check this container before trying again."
	case workspaceRefusedUnrefreshed:
		return "No status change was recorded. Check this container to recover your unsent note."
	case workspaceUnknown:
		return "Krill did not confirm whether the status change was recorded. Check this container's status before trying again."
	case workspaceCommittedUnrefreshed:
		return "The status change was recorded, but this container could not be fully refreshed. Check this container to see its current state."
	default:
		return "This form is out of date. Check this container before trying again."
	}
}

type containerStatusRequest struct {
	Status string  `json:"status"`
	Note   *string `json:"note,omitempty"`
}

type containerStatusSend struct {
	result         workspaceResult
	created        bool
	selfTransition bool
	status         int
	message        string
}

// sendContainerStatus issues the one status POST through the existing write
// client, keeping 201 new-event, 200 self-transition, refusal and unknown apart.
func (app *App) sendContainerStatus(ctx context.Context, containerID uuid.UUID, status store.MilestoneStatus, note string) containerStatusSend {
	body := containerStatusRequest{Status: string(status)}
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		body.Note = &trimmed
	}
	out := containerStatusSend{result: workspaceNotSent}

	err := app.withKrillSession(ctx, func(ctx context.Context, id store.SessionID) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		client := *app.writes
		httpClient := *client.http
		httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client.http = &httpClient
		resp, err := client.Write(ctx, id, http.MethodPost, "milestones/"+containerID.String()+"/status", body)
		if err != nil {
			out.result = workspaceUnknown
			return err
		}
		defer resp.Body.Close() //nolint:errcheck
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		out.status = resp.StatusCode
		switch {
		case resp.StatusCode == http.StatusCreated:
			out.result = workspaceCommitted
			out.created = true
		case resp.StatusCode == http.StatusOK:
			out.result = workspaceCommitted
			out.selfTransition = true
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			out.result = workspaceCommitted
		case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout:
			out.result = workspaceRefused
			out.message = containerStatusAPIError(raw, resp.StatusCode)
		default:
			out.result = workspaceUnknown
		}
		return nil
	})
	if err != nil {
		var rejection *writeRejection
		if !errors.As(err, &rejection) {
			logger.Error("container status submission did not complete", "container", containerID.String(), "error", err)
		}
	}
	return out
}

func containerStatusAPIError(raw []byte, status int) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) == nil && strings.TrimSpace(parsed.Error) != "" {
		return strings.TrimSpace(parsed.Error)
	}
	if trimmed := strings.TrimSpace(string(raw)); trimmed != "" {
		return trimmed
	}
	return http.StatusText(status)
}

func containerStatusRejectionMessage(status int, message string) string {
	reason := strings.TrimSpace(message)
	if reason == "" {
		reason = http.StatusText(status)
	}
	if status == http.StatusConflict {
		return fmt.Sprintf("Krill refused this status report because the container's status changed (%d: %s). No status change was sent.", status, reason)
	}
	return fmt.Sprintf("Krill did not accept this status report (%d: %s). No status change was sent.", status, reason)
}

func containerStatusSuccessToast(actionKey, name string) string {
	switch actionKey {
	case "start":
		return "Started work on " + name + "."
	case "partial":
		return "Reported " + name + " partially complete."
	case "resume":
		return "Resumed work on " + name + "."
	default:
		return "Status reported."
	}
}

func (app *App) deliveryProblemPage(r *http.Request, productID, containerID uuid.UUID, showDelivery bool, detail string) pages.MilestoneDetailPage {
	if strings.TrimSpace(detail) == "" {
		detail = "The container could not be read. See the logs."
	}
	page := pages.MilestoneDetailPage{
		Title: "Could not report status",
		Path:  deliveryDetailPath(productID, containerID, showDelivery),
		Problem: &pages.StatusPage{
			Title:  "Could not report status",
			Detail: detail,
		},
	}
	if productID != uuid.Nil {
		if products, err := app.scopeProducts(r.Context()); err == nil {
			for _, p := range products {
				if p.ID == productID {
					page.Product = productHeaderOf(p)
					break
				}
			}
		}
	}
	return page
}

// renderContainerStatusContextError answers a POST rejected before the
// one-shot submission guard ran, keeping the error inside the selected view.
func (app *App) renderContainerStatusContextError(w http.ResponseWriter, r *http.Request, productID, containerID uuid.UUID, message string) {
	showDelivery := r.PostForm.Get("tab") == milestoneTabDelivery
	var page pages.MilestoneDetailPage
	if product, listing, c, err := app.loadWorkspaceContainer(r.Context(), productID, containerID); err == nil {
		page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
	} else {
		page = app.deliveryProblemPage(r, productID, containerID, showDelivery, message)
	}
	if page.Report != nil {
		page.Report.Token = ""
		page.Report.CanSubmit = false
		page.Report.CheckPath = ""
		page.Report.Feedback = ""
		page.Report.Error = message
	} else {
		page.Report = &pages.ContainerReport{
			ContainerName: page.Title,
			Tab:           deliveryTabField(showDelivery),
			CheckHref:     deliveryCheckPath(productID, containerID, showDelivery, milestoneCheckStatus, nil),
			Error:         message,
		}
	}
	app.renderDeliveryResult(w, r, page, "")
}

// handleContainerStatus sends one of the three reporting transitions after a
// fresh check of the scoped container and expected edge.
func (app *App) handleContainerStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	productID, productErr := uuid.Parse(r.PathValue("pid"))
	containerID, containerErr := uuid.Parse(r.PathValue("mid"))
	if productErr != nil || containerErr != nil {
		page := pages.MilestoneDetailPage{
			Title: "Could not report status",
			Problem: &pages.StatusPage{
				Title:  "Could not report status",
				Detail: "That link does not name a milestone or milepebble.",
			},
		}
		app.renderDeliveryResult(w, r, page, "")
		return
	}

	fields := map[string]bool{
		"workspace_intent": false,
		"action":           false,
		"note":             false,
		"acknowledge":      false,
		"tab":              false,
	}
	if message := app.checkWorkspacePost(w, r, fields); message != "" {
		app.renderContainerStatusContextError(w, r, productID, containerID, message)
		return
	}

	showDelivery, tabOK := deliveryTabSelected(r.PostForm.Get("tab"))
	if !tabOK {
		app.renderContainerStatusContextError(w, r, productID, containerID, "The form could not be read. Open it again from this workspace.")
		return
	}
	actionKey := r.PostForm.Get("action")
	action, knownAction := containerStatusActionByKey(actionKey)
	note := r.PostForm.Get("note")
	draft := url.Values{
		"action":      {actionKey},
		"note":        {note},
		"acknowledge": {r.PostForm.Get("acknowledge")},
		"tab":         {r.PostForm.Get("tab")},
	}

	actor, _ := OperatorSubjectFromContext(r.Context())
	intent := containerStatusIntent(productID, containerID, actor)

	var page pages.MilestoneDetailPage
	var pageReady bool
	var message string
	var selfTransition bool

	result := app.submitWorkspaceOnce(intent, r.PostForm.Get("workspace_intent"), draft, func() workspaceResult {
		product, listing, c, err := app.loadWorkspaceContainer(r.Context(), productID, containerID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				message = "No milestone or milepebble with that id belongs to this product. No status change was sent."
				return workspaceRefused
			}
			logger.Error("could not read container before status report", "container", containerID.String(), "error", err)
			message = "The container could not be read, so no status change was sent."
			return workspaceRefusedUnrefreshed
		}
		refuse := func(msg string) workspaceResult {
			message = msg
			page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
			pageReady = true
			return workspaceRefused
		}

		if !knownAction {
			return refuse("That report action is not available. No status change was sent.")
		}
		if c.Status == action.to {
			return refuse("This container is already " + string(action.to) + ". No status change was sent.")
		}
		if c.Status != action.from {
			return refuse("This container's status is now " + string(c.Status) + ", so that report is no longer available. No status change was sent.")
		}
		if action.key == "start" && strings.TrimSpace(r.PostForm.Get("acknowledge")) != "1" {
			return refuse("Acknowledge that starting work cannot be undone here before sending. No status change was sent.")
		}
		currentOperator, currentOK := app.operatorSubject(r)
		contextOperator, contextOK := OperatorSubjectFromContext(r.Context())
		if !currentOK || !contextOK || currentOperator != contextOperator ||
			!app.canSubmitWorkspace(r) || !app.workspaceSameOrigin(r) {
			return refuse("Only a signed-in Swarm Operator can report status. No status change was sent.")
		}

		outcome := app.sendContainerStatus(r.Context(), containerID, action.to, note)
		selfTransition = outcome.selfTransition
		switch outcome.result {
		case workspaceUnknown:
			page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
			pageReady = true
			return workspaceUnknown
		case workspaceRefused, workspaceNotSent:
			if outcome.result == workspaceNotSent {
				message = "Could not start the submission. No status change was sent."
				page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
				pageReady = true
				return workspaceNotSent
			}
			message = containerStatusRejectionMessage(outcome.status, outcome.message)
			rp, rl, rc, rerr := app.loadWorkspaceContainer(r.Context(), productID, containerID)
			if rerr != nil {
				page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
				pageReady = true
				return workspaceRefusedUnrefreshed
			}
			product, listing, c = rp, rl, rc
			page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
			pageReady = true
			return workspaceRefused
		default:
			rp, rl, rc, rerr := app.loadWorkspaceContainer(r.Context(), productID, containerID)
			if rerr != nil {
				logger.Error("could not refresh container after status report", "container", containerID.String(), "error", rerr)
				page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
				pageReady = true
				return workspaceCommittedUnrefreshed
			}
			product, listing, c = rp, rl, rc
			page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
			pageReady = true
			if !containerReadComplete(page) {
				return workspaceCommittedUnrefreshed
			}
			return workspaceCommitted
		}
	})

	if !pageReady {
		if product, listing, c, err := app.loadWorkspaceContainer(r.Context(), productID, containerID); err == nil {
			page = app.buildContainerDetailView(r, product, listing, c, showDelivery)
		} else {
			page = app.deliveryProblemPage(r, productID, containerID, showDelivery, message)
		}
	}

	var toast string
	keepNote := result == workspaceRefused || result == workspaceRefusedUnrefreshed ||
		result == workspaceNotSent || result == workspacePending || result == workspaceStale

	report := page.Report
	if report == nil && app.canSubmitWorkspace(r) {
		report = &pages.ContainerReport{
			ContainerName: page.Title,
			Tab:           deliveryTabField(showDelivery),
		}
		page.Report = report
	}
	if report != nil {
		report.Error = message
		if keepNote {
			report.Note = note
		}
		if app.canSubmitWorkspace(r) {
			before := app.workspaceAttemptOf(intent)
			app.prepareContainerReport(r, &page, intent, before, false)
		} else {
			report.Token = ""
			report.CanSubmit = false
			report.CheckPath = ""
		}
	} else if strings.TrimSpace(message) != "" {
		page.Report = &pages.ContainerReport{
			ContainerName: page.Title,
			Tab:           deliveryTabField(showDelivery),
			CheckHref:     deliveryCheckPath(productID, containerID, showDelivery, milestoneCheckStatus, nil),
			Error:         message,
		}
	}
	switch result {
	case workspacePending, workspaceRefusedUnrefreshed, workspaceUnknown, workspaceCommittedUnrefreshed, workspaceStale:
		if page.Report != nil {
			page.Report.Feedback = containerRecoveryFeedback(result)
			if page.Report.CheckHref != "" {
				page.Report.CheckPath = page.Report.CheckHref
			}
		}
	}
	if page.Report != nil && result == workspaceCommitted && selfTransition {
		page.Report.Feedback = "This container was already " + string(action.to) + ". No new status change or note was recorded."
	}

	if result == workspaceCommitted && !selfTransition {
		toast = containerStatusSuccessToast(actionKey, page.Title)
		if !isHXRequest(r) {
			flashSuccess(w, toast)
			http.Redirect(w, r, deliveryDetailPath(productID, containerID, showDelivery), http.StatusSeeOther)
			return
		}
	}
	app.renderDeliveryResult(w, r, page, toast)
}
