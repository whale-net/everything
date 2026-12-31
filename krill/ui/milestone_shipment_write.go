// Per-item shipment confirmation on the Milestone detail's Delivery view.
// Every write rechecks the operator, same-origin request, container status and
// the item's membership in that container's own fresh unshipped breakdown
// before issuing one api shipment POST.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

const (
	milestoneCheckShipment  = "shipment"
	shipmentItemQuery       = "item"
	containerShipmentAction = "ship-container-item"
)

type containerShipmentRequest struct {
	EntityID string `json:"entity_id"`
}

type shipmentCheckAttemptKey struct{}

type shipmentCheckAttemptValue struct {
	itemID uuid.UUID
	before workspaceAttempt
}

func withShipmentCheckAttempt(r *http.Request, itemID uuid.UUID, before workspaceAttempt) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), shipmentCheckAttemptKey{}, shipmentCheckAttemptValue{
		itemID: itemID,
		before: before,
	}))
}

func shipmentCheckAttemptOf(r *http.Request, itemID uuid.UUID) (workspaceAttempt, bool) {
	value, ok := r.Context().Value(shipmentCheckAttemptKey{}).(shipmentCheckAttemptValue)
	if !ok || value.itemID != itemID {
		return workspaceAttempt{}, false
	}
	return value.before, true
}

func shipmentContainerEligible(status store.MilestoneStatus) bool {
	return status == store.MilestoneStatusInProgress || status == store.MilestoneStatusPartiallyComplete
}

func containerShipmentPath(productID, containerID, entityID uuid.UUID) string {
	return productHref(productID, milestonesSuffix+"/"+containerID.String()+"/items/"+entityID.String()+"/ship")
}

func containerShipmentIntent(productID, containerID, entityID uuid.UUID, actor store.Subject) workspaceIntent {
	return workspaceIntent{
		actor:   actor,
		action:  containerShipmentAction,
		product: productID,
		target:  containerID.String() + "/" + entityID.String(),
	}
}

func containerShipmentCheckHref(productID, containerID, entityID uuid.UUID) string {
	return deliveryCheckPath(productID, containerID, true, milestoneCheckShipment,
		url.Values{shipmentItemQuery: {entityID.String()}})
}

func shipmentCheckItem(r *http.Request) (uuid.UUID, bool) {
	if detailCheckOf(r) != milestoneCheckShipment {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(r.URL.Query().Get(shipmentItemQuery))
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}

func deliveryEntityLabelInDoc(doc slice.Document, id uuid.UUID) (string, bool) {
	for _, f := range doc.Features {
		if f.ID == id {
			return fmt.Sprintf("C%d -- %s", f.DisplayNumber, f.Name), true
		}
	}
	for _, r := range doc.Requirements {
		if r.ID == id {
			return fmt.Sprintf("%s -- %s", r.Kind, r.Name), true
		}
	}
	return "", false
}

func shipmentDocState(shipped, unshipped slice.Document, id uuid.UUID) (state, label string) {
	if label, ok := deliveryEntityLabelInDoc(shipped, id); ok {
		return "shipped", label
	}
	if label, ok := deliveryEntityLabelInDoc(unshipped, id); ok {
		return "unshipped", label
	}
	return "", ""
}

func deliveryEntityInBreakdown(b *pages.DeliveryBreakdown, id string) (state, label string) {
	if b == nil {
		return "", ""
	}
	for _, e := range b.Shipped {
		if e.ID == id {
			return "shipped", e.Label
		}
	}
	for _, e := range b.Unshipped {
		if e.ID == id {
			return "unshipped", e.Label
		}
	}
	return "", ""
}

func shipmentRecoveryFeedback(result workspaceResult) string {
	switch result {
	case workspacePending:
		return "A shipment is still being sent. Check this item and container before trying again."
	case workspaceRefusedUnrefreshed:
		return "No shipment was recorded. Check this item and container before trying again."
	case workspaceUnknown:
		return "Krill did not confirm whether this shipment was recorded. Check this item and container before trying again."
	case workspaceCommittedUnrefreshed:
		return "The shipment was recorded, but this container could not be fully refreshed. Check this item and container to see its current state."
	default:
		return "This form is out of date. Check this item and container before trying again."
	}
}

func shipmentStatusRefusal(status store.MilestoneStatus) string {
	return "This container's status is now " + string(status) +
		"; items can only be marked shipped while work is in progress or partially complete. No shipment was sent."
}

func shipmentRejectionMessage(page *pages.MilestoneDetailPage, entityID uuid.UUID) string {
	if page.Delivery != nil && page.Delivery.Error == "" {
		state, label := deliveryEntityInBreakdown(page.Delivery, entityID.String())
		switch state {
		case "shipped":
			return "This item already has a shipment record on this container. No shipment was sent by this attempt."
		case "unshipped":
			return "Krill did not accept this shipment for " + label + ". No shipment was sent."
		}
	}
	return "Krill refused this shipment. No shipment was sent."
}

type shipmentUnresolved struct {
	id     uuid.UUID
	result workspaceResult
}

// unresolvedShipmentIntents lists local shipment attempts for this operator,
// product and container that still need an explicit check before retrying.
func (app *App) unresolvedShipmentIntents(actor store.Subject, productID, containerID uuid.UUID) []shipmentUnresolved {
	s := &app.workspaceSubmissions
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := containerID.String() + "/"
	out := make([]shipmentUnresolved, 0)
	for intent, attempt := range s.intents {
		if intent.actor != actor || intent.action != containerShipmentAction || intent.product != productID {
			continue
		}
		if !strings.HasPrefix(intent.target, prefix) {
			continue
		}
		if attempt.result != workspacePending && !attempt.result.needsCheck() {
			continue
		}
		id, err := uuid.Parse(strings.TrimPrefix(intent.target, prefix))
		if err != nil {
			continue
		}
		out = append(out, shipmentUnresolved{id: id, result: attempt.result})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id.String() < out[j].id.String() })
	return out
}

// prepareShipmentActions builds each eligible unshipped row's inline
// confirmation and the page-level explicit check/recovery notice.
func (app *App) prepareShipmentActions(r *http.Request, page *pages.MilestoneDetailPage, product store.Product, c taskContainer, showDelivery bool) {
	if page == nil || page.Delivery == nil {
		return
	}
	page.ShipmentCheck = nil
	for i := range page.Delivery.Unshipped {
		page.Delivery.Unshipped[i].Shipment = nil
	}
	for i := range page.Delivery.Shipped {
		page.Delivery.Shipped[i].Shipment = nil
	}
	if !showDelivery || !app.canSubmitWorkspace(r) {
		return
	}
	actor, ok := app.operatorSubject(r)
	if !ok {
		return
	}

	fresh := containerReadComplete(*page)
	deliveryRead := page.Delivery.Error == ""
	eligibleStatus := shipmentContainerEligible(c.Status)
	checkItem, hasCheck := shipmentCheckItem(r)

	rowTokens := make(map[uuid.UUID]bool)
	rowResults := make(map[uuid.UUID]workspaceResult)
	for i := range page.Delivery.Unshipped {
		e := &page.Delivery.Unshipped[i]
		id, err := uuid.Parse(e.ID)
		if err != nil {
			continue
		}
		intent := containerShipmentIntent(product.ID, c.ID, id, actor)
		checkedCard := hasCheck && checkItem == id
		before, haveBefore := workspaceAttempt{}, false
		if checkedCard {
			before, haveBefore = shipmentCheckAttemptOf(r, id)
		}
		if !haveBefore {
			before = app.workspaceAttemptOf(intent)
		}
		eligible := deliveryRead && eligibleStatus && fresh
		token, result := app.workspaceForm(intent, before, checkedCard, fresh, eligible)
		rowResults[id] = result
		if token == "" {
			continue
		}
		rowTokens[id] = true
		e.Shipment = &pages.ItemShipment{
			ItemID:        e.ID,
			ItemLabel:     e.Label,
			ContainerName: c.Name,
			PostPath:      containerShipmentPath(product.ID, c.ID, id),
			Token:         token,
			CanSubmit:     true,
			Active:        checkedCard,
			CheckHref:     containerShipmentCheckHref(product.ID, c.ID, id),
		}
	}

	if hasCheck {
		page.ShipmentCheck = app.buildShipmentCheckNotice(r, page, product, c, checkItem, fresh, deliveryRead, eligibleStatus, rowTokens, rowResults)
		return
	}

	for _, unresolved := range app.unresolvedShipmentIntents(actor, product.ID, c.ID) {
		if rowTokens[unresolved.id] {
			continue
		}
		_, label := deliveryEntityInBreakdown(page.Delivery, unresolved.id.String())
		href := containerShipmentCheckHref(product.ID, c.ID, unresolved.id)
		page.ShipmentCheck = &pages.ItemShipment{
			ItemID:        unresolved.id.String(),
			ItemLabel:     label,
			ContainerName: c.Name,
			Feedback:      shipmentRecoveryFeedback(unresolved.result),
			CheckHref:     href,
			CheckPath:     href,
		}
		break
	}
}

// buildShipmentCheckNotice rechecks precisely the submitted item on this
// container's own breakdown and never infers shipment from anything else.
func (app *App) buildShipmentCheckNotice(r *http.Request, page *pages.MilestoneDetailPage, product store.Product, c taskContainer, itemID uuid.UUID, fresh, deliveryRead, eligibleStatus bool, rowTokens map[uuid.UUID]bool, rowResults map[uuid.UUID]workspaceResult) *pages.ItemShipment {
	href := containerShipmentCheckHref(product.ID, c.ID, itemID)
	notice := &pages.ItemShipment{
		ItemID:        itemID.String(),
		ContainerName: c.Name,
		CheckHref:     href,
	}
	if !deliveryRead {
		notice.CheckState = "unverifiable"
		notice.Feedback = "This container's delivery scope could not be read, so this item's shipment state could not be verified."
		notice.CheckPath = href
		return notice
	}
	state, label := deliveryEntityInBreakdown(page.Delivery, itemID.String())
	notice.ItemLabel = label
	if state == "" {
		notice.CheckState = "unverifiable"
		notice.Feedback = "This item is not associated with this container's shipped or unshipped scope."
		notice.CheckPath = href
		return notice
	}
	notice.CheckState = state
	switch state {
	case "shipped":
		if !fresh {
			notice.Feedback = "This container could not be fully refreshed."
			notice.CheckPath = href
			return notice
		}
		actor, _ := app.operatorSubject(r)
		intent := containerShipmentIntent(product.ID, c.ID, itemID, actor)
		before, ok := shipmentCheckAttemptOf(r, itemID)
		if !ok {
			before = app.workspaceAttemptOf(intent)
		}
		app.workspaceForm(intent, before, true, fresh, false)
		return notice
	case "unshipped":
		if !fresh {
			notice.Feedback = "This container could not be fully refreshed, so no shipment can be sent until a fresh check succeeds."
			notice.CheckPath = href
			return notice
		}
		if !eligibleStatus {
			notice.Feedback = "This container's status no longer allows marking items shipped."
			return notice
		}
		if rowTokens[itemID] {
			notice.Feedback = "Review the item and confirm again before marking it shipped."
			return notice
		}
		result := rowResults[itemID]
		if result == workspaceReady {
			result = workspaceStale
		}
		notice.Feedback = shipmentRecoveryFeedback(result)
		notice.CheckPath = href
	}
	return notice
}

func (app *App) shipmentProblemPage(r *http.Request, productID, containerID uuid.UUID, detail string) pages.MilestoneDetailPage {
	if strings.TrimSpace(detail) == "" {
		detail = "The container could not be read. See the logs."
	}
	page := pages.MilestoneDetailPage{
		Title: "Could not verify shipment",
		Path:  deliveryDetailPath(productID, containerID, true),
		Problem: &pages.StatusPage{
			Title:  "Could not verify shipment",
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

func shipmentProblemCheckNotice(productID, containerID, entityID uuid.UUID, containerName, reason string) *pages.ItemShipment {
	if strings.TrimSpace(containerName) == "" {
		containerName = containerID.String()
	}
	href := containerShipmentCheckHref(productID, containerID, entityID)
	return &pages.ItemShipment{
		ItemID:        entityID.String(),
		ContainerName: containerName,
		CheckState:    "unverifiable",
		Feedback:      reason,
		CheckHref:     href,
		CheckPath:     href,
	}
}

func (app *App) setShipmentRecoveryNotice(page *pages.MilestoneDetailPage, productID, containerID, entityID uuid.UUID, itemLabel, containerName, message string, result workspaceResult) {
	href := containerShipmentCheckHref(productID, containerID, entityID)
	if strings.TrimSpace(itemLabel) == "" && page != nil {
		_, itemLabel = deliveryEntityInBreakdown(page.Delivery, entityID.String())
	}
	if strings.TrimSpace(containerName) == "" && page != nil && strings.TrimSpace(page.Title) != "" {
		containerName = page.Title
	}
	if strings.TrimSpace(containerName) == "" {
		containerName = containerID.String()
	}
	notice := &pages.ItemShipment{
		ItemID:        entityID.String(),
		ItemLabel:     itemLabel,
		ContainerName: containerName,
		Feedback:      shipmentRecoveryFeedback(result),
		CheckHref:     href,
		CheckPath:     href,
	}
	if message != "" {
		notice.Error = message
	}
	page.ShipmentCheck = notice
}

func (app *App) setShipmentErrorNotice(page *pages.MilestoneDetailPage, productID, containerID, entityID uuid.UUID, itemLabel, containerName, message string) {
	if strings.TrimSpace(itemLabel) == "" && page != nil {
		_, itemLabel = deliveryEntityInBreakdown(page.Delivery, entityID.String())
	}
	if strings.TrimSpace(containerName) == "" && page != nil && strings.TrimSpace(page.Title) != "" {
		containerName = page.Title
	}
	if strings.TrimSpace(containerName) == "" {
		containerName = containerID.String()
	}
	page.ShipmentCheck = &pages.ItemShipment{
		ItemID:        entityID.String(),
		ItemLabel:     itemLabel,
		ContainerName: containerName,
		Error:         message,
		CheckHref:     containerShipmentCheckHref(productID, containerID, entityID),
	}
}

// attachShipmentRefusal puts a known refusal inline on its row when the row
// still offers a fresh form, otherwise in the page-level notice.
func (app *App) attachShipmentRefusal(page *pages.MilestoneDetailPage, productID, containerID, entityID uuid.UUID, containerName, message string) {
	if page.Delivery != nil {
		for i := range page.Delivery.Unshipped {
			e := &page.Delivery.Unshipped[i]
			if e.ID != entityID.String() {
				continue
			}
			if e.Shipment != nil {
				e.Shipment.Error = message
				e.Shipment.Active = true
				return
			}
			app.setShipmentErrorNotice(page, productID, containerID, entityID, e.Label, containerName, message)
			return
		}
		for i := range page.Delivery.Shipped {
			e := &page.Delivery.Shipped[i]
			if e.ID != entityID.String() {
				continue
			}
			app.setShipmentErrorNotice(page, productID, containerID, entityID, e.Label, containerName, message)
			return
		}
	}
	app.setShipmentErrorNotice(page, productID, containerID, entityID, "", containerName, message)
}

func shipmentSuccessToast(page *pages.MilestoneDetailPage, entityID uuid.UUID, fallbackLabel, fallbackContainer string) string {
	label := fallbackLabel
	container := fallbackContainer
	if page != nil {
		if strings.TrimSpace(page.Title) != "" {
			container = page.Title
		}
		if page.Delivery != nil && page.Delivery.Error == "" {
			if _, current := deliveryEntityInBreakdown(page.Delivery, entityID.String()); current != "" {
				label = current
			}
		}
	}
	if strings.TrimSpace(label) == "" {
		label = entityID.String()
	}
	if strings.TrimSpace(container) == "" {
		container = "this container"
	}
	return "Marked " + label + " shipped on " + container + "."
}

func (app *App) renderShipmentContextError(w http.ResponseWriter, r *http.Request, productID, containerID, entityID uuid.UUID, message string) {
	var page pages.MilestoneDetailPage
	containerName := ""
	if product, listing, c, err := app.loadWorkspaceContainer(r.Context(), productID, containerID); err == nil {
		containerName = c.Name
		page = app.buildContainerDetailView(r, product, listing, c, true)
	} else {
		page = app.shipmentProblemPage(r, productID, containerID, message)
	}
	app.attachShipmentRefusal(&page, productID, containerID, entityID, containerName, message)
	app.renderDeliveryResult(w, r, page, "")
}

// handleContainerShipment sends one item's shipment after rechecking the
// scoped container, fresh status, confirmation and own unshipped membership.
func (app *App) handleContainerShipment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	productID, productErr := uuid.Parse(r.PathValue("pid"))
	containerID, containerErr := uuid.Parse(r.PathValue("mid"))
	entityID, entityErr := uuid.Parse(r.PathValue("entityID"))
	if productErr != nil || containerErr != nil || entityErr != nil {
		page := pages.MilestoneDetailPage{
			Title: "Could not mark item shipped",
			Problem: &pages.StatusPage{
				Title:  "Could not mark item shipped",
				Detail: "That link does not name a product, milestone or item.",
			},
		}
		app.renderDeliveryResult(w, r, page, "")
		return
	}

	fields := map[string]bool{
		"workspace_intent": false,
		"confirm":          false,
	}
	if message := app.checkWorkspacePost(w, r, fields); message != "" {
		app.renderShipmentContextError(w, r, productID, containerID, entityID, message)
		return
	}

	confirm := r.PostForm.Get("confirm")
	actor, _ := OperatorSubjectFromContext(r.Context())
	intent := containerShipmentIntent(productID, containerID, entityID, actor)

	var page pages.MilestoneDetailPage
	var pageReady bool
	var message string
	var submittedLabel string
	var submittedContainer string
	var builtProduct store.Product
	var builtContainer taskContainer
	var builtValid bool

	result := app.submitWorkspaceOnce(intent, r.PostForm.Get("workspace_intent"), url.Values{"confirm": {confirm}}, func() workspaceResult {
		product, listing, c, err := app.loadWorkspaceContainer(r.Context(), productID, containerID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				message = "No milestone or milepebble with that id belongs to this product. No shipment was sent."
				return workspaceRefused
			}
			logger.Error("could not read container before shipment", "container", containerID.String(), "error", err)
			message = "The container could not be read, so no shipment was sent."
			return workspaceRefusedUnrefreshed
		}
		builtProduct, builtContainer, builtValid = product, c, true
		refuse := func(msg string, res workspaceResult) workspaceResult {
			message = msg
			page = app.buildContainerDetailView(r, product, listing, c, true)
			pageReady = true
			return res
		}

		if !shipmentContainerEligible(c.Status) {
			return refuse(shipmentStatusRefusal(c.Status), workspaceRefused)
		}
		if strings.TrimSpace(confirm) != "1" {
			return refuse("Confirm that marking this item shipped cannot be undone before sending. No shipment was sent.", workspaceRefused)
		}
		currentOperator, currentOK := app.operatorSubject(r)
		contextOperator, contextOK := OperatorSubjectFromContext(r.Context())
		if !currentOK || !contextOK || currentOperator != contextOperator ||
			!app.canSubmitWorkspace(r) || !app.workspaceSameOrigin(r) {
			return refuse("Only a signed-in Swarm Operator can mark items shipped. No shipment was sent.", workspaceRefused)
		}
		shipped, unshipped, err := app.spec.DeliveryBreakdown(r.Context(), c.ID)
		if err != nil {
			logger.Error("could not read delivery scope before shipment",
				"container", c.ID.String(), "item", entityID.String(), "error", err)
			return refuse("This container's delivery scope could not be read, so no shipment was sent.", workspaceRefusedUnrefreshed)
		}
		state, label := shipmentDocState(shipped, unshipped, entityID)
		submittedLabel = label
		submittedContainer = c.Name
		switch state {
		case "shipped":
			return refuse("This item already has a shipment record on this container. No shipment was sent.", workspaceRefused)
		case "unshipped":
		default:
			return refuse("This item is not an unshipped item delivered by this container. No shipment was sent.", workspaceRefused)
		}

		outcome := app.writeWorkspace(r.Context(), "milestones/"+containerID.String()+"/shipped",
			containerShipmentRequest{EntityID: entityID.String()})
		switch outcome {
		case workspaceUnknown:
			page = app.buildContainerDetailView(r, product, listing, c, true)
			pageReady = true
			return workspaceUnknown
		case workspaceRefused, workspaceNotSent:
			if outcome == workspaceNotSent {
				return refuse("Could not start the shipment submission. No shipment was sent.", workspaceNotSent)
			}
			rp, rl, rc, rerr := app.loadWorkspaceContainer(r.Context(), productID, containerID)
			if rerr != nil {
				page = app.buildContainerDetailView(r, product, listing, c, true)
				pageReady = true
				message = "Krill refused this shipment. No shipment was sent; the container could not be refreshed."
				return workspaceRefusedUnrefreshed
			}
			product, listing, c = rp, rl, rc
			builtProduct, builtContainer, builtValid = product, c, true
			if c.Name != "" {
				submittedContainer = c.Name
			}
			page = app.buildContainerDetailView(r, product, listing, c, true)
			pageReady = true
			message = shipmentRejectionMessage(&page, entityID)
			return workspaceRefused
		default:
			rp, rl, rc, rerr := app.loadWorkspaceContainer(r.Context(), productID, containerID)
			if rerr != nil {
				logger.Error("could not refresh container after shipment",
					"container", containerID.String(), "item", entityID.String(), "error", rerr)
				page = app.buildContainerDetailView(r, product, listing, c, true)
				pageReady = true
				return workspaceCommittedUnrefreshed
			}
			product, listing, c = rp, rl, rc
			builtProduct, builtContainer, builtValid = product, c, true
			page = app.buildContainerDetailView(r, product, listing, c, true)
			pageReady = true
			if !containerReadComplete(page) {
				return workspaceCommittedUnrefreshed
			}
			return workspaceCommitted
		}
	})

	if !pageReady {
		if product, listing, c, err := app.loadWorkspaceContainer(r.Context(), productID, containerID); err == nil {
			builtProduct, builtContainer, builtValid = product, c, true
			page = app.buildContainerDetailView(r, product, listing, c, true)
		} else {
			page = app.shipmentProblemPage(r, productID, containerID, message)
		}
	}
	if builtValid {
		app.prepareShipmentActions(r, &page, builtProduct, builtContainer, true)
	}
	if submittedContainer == "" {
		submittedContainer = builtContainer.Name
	}
	if submittedContainer == "" && page.Title != "" {
		submittedContainer = page.Title
	}

	var toast string
	switch result {
	case workspaceCommitted:
		toast = shipmentSuccessToast(&page, entityID, submittedLabel, submittedContainer)
	case workspaceRefused, workspaceNotSent:
		app.attachShipmentRefusal(&page, productID, containerID, entityID, submittedContainer, message)
	case workspaceRefusedUnrefreshed:
		app.setShipmentRecoveryNotice(&page, productID, containerID, entityID, submittedLabel, submittedContainer, message, result)
	case workspaceUnknown, workspaceCommittedUnrefreshed, workspacePending, workspaceStale:
		app.setShipmentRecoveryNotice(&page, productID, containerID, entityID, submittedLabel, submittedContainer, "", result)
	default:
		app.attachShipmentRefusal(&page, productID, containerID, entityID, submittedContainer, message)
	}

	if result == workspaceCommitted {
		if !isHXRequest(r) {
			flashSuccess(w, toast)
			http.Redirect(w, r, deliveryDetailPath(productID, containerID, true), http.StatusSeeOther)
			return
		}
	}
	app.renderDeliveryResult(w, r, page, toast)
}
