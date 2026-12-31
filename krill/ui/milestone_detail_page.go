// The Milestone detail page: one milestone or milepebble with its status, outcome,
// cuts, delivered scope and properties rail. Both kinds share one URL; the
// delivery listing decides which the id names.
package main

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

const milestoneDeliveryQuery = "?tab=delivery"

// handleProductMilestoneDetail resolves the container only within the requested
// product's delivery listing.
func (app *App) handleProductMilestoneDetail(w http.ResponseWriter, r *http.Request) {
	pid, err := uuid.Parse(r.PathValue("pid"))
	if err != nil {
		app.renderMilestoneDetailProblem(w, r, store.Product{}, http.StatusNotFound, "That link does not name a product.")
		return
	}
	products, err := app.scopeProducts(r.Context())
	if err != nil {
		logger.Error("milestone detail: product scope read failed", "error", err)
		app.renderMilestoneDetailProblem(w, r, store.Product{}, http.StatusInternalServerError,
			"The product list could not be read. See the logs.")
		return
	}
	var product store.Product
	for _, p := range products {
		if p.ID == pid {
			product = p
			break
		}
	}
	if product.ID == uuid.Nil {
		app.renderMilestoneDetailProblem(w, r, product, http.StatusNotFound, "No product in your scope matches that id.")
		return
	}
	r = withCurrentProduct(r, product)
	if r.Header.Get("HX-Request") == "" {
		setLastViewedProductCookie(w, product.ID)
	}

	mid, err := uuid.Parse(r.PathValue("mid"))
	if err != nil {
		app.renderMilestoneDetailProblem(w, r, product, http.StatusNotFound,
			"That link does not name a milestone or milepebble.")
		return
	}

	operator := app.canSubmitWorkspace(r)
	var statusIntent workspaceIntent
	var statusBefore workspaceAttempt
	if operator {
		if actor, ok := app.operatorSubject(r); ok {
			statusIntent = containerStatusIntent(product.ID, mid, actor)
			statusBefore = app.workspaceAttemptOf(statusIntent)
			if checkItem, ok := shipmentCheckItem(r); ok {
				intent := containerShipmentIntent(product.ID, mid, checkItem, actor)
				r = withShipmentCheckAttempt(r, checkItem, app.workspaceAttemptOf(intent))
			}
		} else {
			operator = false
		}
	}

	showDelivery := r.URL.Query().Get("tab") == milestoneTabDelivery

	// Read unfiltered so a container whose status a table filter hides still opens by id.
	listing, err := app.spec.Delivery(r.Context(), product.ID, nil)
	if err != nil {
		logger.Error("milestone detail: delivery listing read failed",
			"product", product.ID.String(), "container", mid.String(), "error", err)
		if operator && detailCheckOf(r) == milestoneCheckShipment {
			if itemID, ok := shipmentCheckItem(r); ok {
				page := app.shipmentProblemPage(r, product.ID, mid,
					"This container could not be read, so whether this item is shipped could not be verified.")
				page.ShipmentCheck = shipmentProblemCheckNotice(product.ID, mid, itemID, "",
					"This container could not be read, so this item's shipment state could not be verified.")
				app.renderContainerDetail(w, r, page, http.StatusOK)
				return
			}
		}
		if operator && (detailCheckOf(r) == milestoneCheckStatus || statusBefore.result.needsCheck()) {
			page := app.deliveryProblemPage(r, product.ID, mid, showDelivery,
				"This container's current status and history could not be checked.")
			feedback := "This container could not be fully read. Check this container before reporting a status."
			if statusBefore.result.needsCheck() {
				feedback = containerRecoveryFeedback(statusBefore.result)
			}
			checkPath := deliveryCheckPath(product.ID, mid, showDelivery, milestoneCheckStatus, nil)
			page.Report = &pages.ContainerReport{
				ContainerName: "This container",
				Tab:           deliveryTabField(showDelivery),
				CheckHref:     checkPath,
				CheckPath:     checkPath,
				Feedback:      feedback,
			}
			app.renderContainerDetail(w, r, page, http.StatusOK)
			return
		}
		app.renderMilestoneDetailProblem(w, r, product, http.StatusInternalServerError,
			"The product's milestones could not be read. See the logs.")
		return
	}

	container, found := resolveTaskContainer(listing, mid)
	if !found {
		if operator && detailCheckOf(r) == milestoneCheckShipment {
			if itemID, ok := shipmentCheckItem(r); ok {
				page := app.shipmentProblemPage(r, product.ID, mid,
					"No milestone or milepebble with that id belongs to this product.")
				page.ShipmentCheck = shipmentProblemCheckNotice(product.ID, mid, itemID, "",
					"This container is no longer in this product, so this item's shipment state could not be verified.")
				app.renderContainerDetail(w, r, page, http.StatusOK)
				return
			}
		}
		app.renderMilestoneDetailProblem(w, r, product, http.StatusNotFound,
			"No milestone or milepebble with that id belongs to this product.")
		return
	}

	page := app.buildContainerDetailView(r, product, listing, container, showDelivery)
	if operator {
		app.prepareContainerReport(r, &page, statusIntent, statusBefore, detailCheckOf(r) == milestoneCheckStatus)
	}
	app.renderContainerDetail(w, r, page, http.StatusOK)
}

// buildContainerDetail assembles the selected view for a resolved container.
func (app *App) buildContainerDetail(r *http.Request, product store.Product, listing slice.DeliveryListing, c taskContainer) pages.MilestoneDetailPage {
	return app.buildContainerDetailView(r, product, listing, c, r.URL.Query().Get("tab") == milestoneTabDelivery)
}

// buildContainerDetailView assembles the selected view when the caller already
// knows the selected tab (a form POST carries it in the form body).
func (app *App) buildContainerDetailView(r *http.Request, product store.Product, listing slice.DeliveryListing, c taskContainer, showDelivery bool) pages.MilestoneDetailPage {
	page := buildMilestoneDetailPage(product, c)
	ctx := r.Context()
	page.ShowDelivery = showDelivery
	if page.ShowDelivery {
		page.Path = page.DeliveryPath
		if c.ParentID != uuid.Nil {
			page.Crumbs[len(page.Crumbs)-2].Href += milestoneDeliveryQuery
		}
	} else {
		page.Outcome = milestoneDetailOutcomeOf(listing, c.ID)
		page.Milepebbles = app.milestoneDetailMilepebbles(ctx, product.ID, c)
	}

	// One direct breakdown read serves the overview summary, the Delivery tab
	// count, the rail and the Delivery card, so those surfaces cannot disagree.
	delivery := app.milestoneDeliveryBreakdown(ctx, c)
	delivery.ReloadPath = page.DeliveryPath
	page.Delivery = delivery
	page.Rail = app.buildMilestoneDetailRailFor(r, product, listing, c, delivery)
	if page.ShowDelivery {
		page.Rail.StatusHistoryPath += milestoneDeliveryQuery
	}
	delivery.TasksAllDoneWarning = page.Rail.TasksAllDoneWarning
	page.Report = app.containerReportBase(r, product, c, showDelivery)
	app.prepareShipmentActions(r, &page, product, c, showDelivery)
	return page
}

func (app *App) renderContainerDetail(w http.ResponseWriter, r *http.Request, page pages.MilestoneDetailPage, status int) {
	w.Header().Add("Vary", "HX-Request")
	body := pages.MilestoneDetail(page)
	if r.Header.Get("HX-Request") != "" {
		renderFragment(w, r, body)
		return
	}
	app.renderShellStatus(w, r, page.Title, r.URL.Path, body, status)
}

// buildMilestoneDetailRailFor reads the rail's figures independently; a failed
// read marks only its own row, never reading as zero.
func (app *App) buildMilestoneDetailRailFor(r *http.Request, product store.Product, listing slice.DeliveryListing, c taskContainer, delivery *pages.DeliveryBreakdown) pages.MilestoneRail {
	reads := app.readMilestoneRailProgress(r.Context(), product.ID, c)
	if reads.ProgressErr != nil {
		logger.Error("milestone detail: progress read failed",
			"container", c.ID.String(), "error", reads.ProgressErr)
	}

	history := app.readMilestoneRailHistory(r.Context(), c)
	reads.History = history.History
	reads.HistoryErr = history.HistoryErr
	reads.Delivery = delivery

	return buildMilestoneDetailRail(product.ID, milestoneRailEntry(listing, c.ID), c, reads)
}

// milestoneDeliveryBreakdown reads the Delivery card through the same query the
// MCP get_delivery_breakdown tool wraps, ungated by status. A failed read costs
// only this card.
func (app *App) milestoneDeliveryBreakdown(ctx context.Context, c taskContainer) *pages.DeliveryBreakdown {
	shipped, unshipped, err := app.spec.DeliveryBreakdown(ctx, c.ID)
	if err != nil {
		logger.Error("milestone detail: delivery breakdown read failed",
			"container", c.ID.String(), "error", err)
		return &pages.DeliveryBreakdown{
			Error: "This container's delivered scope could not be read. See the logs.",
		}
	}
	b := deliveryBreakdownOf(c.Status, shipped, unshipped)
	return &b
}

// buildMilestoneDetailPage builds the header from the resolved container alone,
// as a pure function; cards and rail come from separate reads the caller adds.
func buildMilestoneDetailPage(product store.Product, c taskContainer) pages.MilestoneDetailPage {
	path := milestoneDetailHref(product.ID, c.ID)
	return pages.MilestoneDetailPage{
		Product:       productHeaderOf(product),
		Path:          path,
		OverviewPath:  path,
		DeliveryPath:  path + milestoneDeliveryQuery,
		ID:            c.ID.String(),
		Kind:          c.Kind,
		Crumbs:        milestoneDetailCrumbsOf(productHeaderOf(product), product.ID, c),
		Title:         c.Name,
		Status:        string(c.Status),
		TasksPath:     productTaskContainerHref(product.ID, tasksSuffix, c),
		BoardPath:     productTaskContainerHref(product.ID, boardSuffix, c),
		WorkScopeNote: milestoneDetailWorkScopeNote(c),
	}
}

// milestoneDetailWorkScopeNote says when the work views reach beyond this
// container. A milestone's Tasks and Board include tasks on its milepebbles,
// while the direct figures exclude child rollups.
func milestoneDetailWorkScopeNote(c taskContainer) string {
	if len(c.Milepebbles) == 0 {
		return ""
	}
	return "Tasks and Board include work on this milestone's milepebbles."
}

// milestoneDetailOutcomeOf is the container's own outcome sentence from the
// listing, never its parent's.
func milestoneDetailOutcomeOf(listing slice.DeliveryListing, id uuid.UUID) string {
	for _, m := range listing.Milestones {
		if m.ID == id {
			return deref(m.Outcome)
		}
		for _, mp := range m.Milepebbles {
			if mp.ID == id {
				return deref(mp.Outcome)
			}
		}
	}
	return ""
}

// milestoneDetailMilepebbles builds one row per cut using the single-container
// progress read, so shipped cuts still show bars. A failed read costs only the
// bars, which say so rather than "No tasks yet".
func (app *App) milestoneDetailMilepebbles(ctx context.Context, productID uuid.UUID, c taskContainer) []pages.MilestoneDetailMilepebble {
	if len(c.Milepebbles) == 0 {
		return nil
	}
	rows := make([]pages.MilestoneDetailMilepebble, 0, len(c.Milepebbles))
	progress, err := app.containerMilepebbleProgress(ctx, productID, c.ID)
	if err != nil {
		logger.Error("milestone detail: milepebble progress read failed",
			"product", productID.String(), "milestone", c.ID.String(), "error", err)
	}
	for _, mp := range c.Milepebbles {
		row := pages.MilestoneDetailMilepebble{
			ID:         mp.ID.String(),
			Name:       mp.Name,
			DetailPath: milestoneDetailHref(productID, mp.ID),
			// Work views scoped to the milepebble itself, not its parent.
			TasksPath: productTaskContainerHref(productID, tasksSuffix, taskContainer{
				ID:     mp.ID,
				Name:   mp.Name,
				Kind:   string(store.MilestoneKindMilepebble),
				Status: mp.Status,
			}),
			BoardPath: productTaskContainerHref(productID, boardSuffix, taskContainer{
				ID:     mp.ID,
				Name:   mp.Name,
				Kind:   string(store.MilestoneKindMilepebble),
				Status: mp.Status,
			}),
			Status: string(mp.Status),
			// progressCell is the Milestones table's builder, so accounting matches.
			ProgressCell: progressCell(progress[mp.ID], mp.ID),
		}
		rows = append(rows, row)
	}
	return rows
}

// containerMilepebbleProgress indexes a milestone's progress by milepebble id; the
// read carries the parent id in Milestone, so keying on it would collide.
func (app *App) containerMilepebbleProgress(ctx context.Context, productID, milestoneID uuid.UUID) (map[uuid.UUID]store.ContainerTaskProgress, error) {
	scopeID, err := app.soleScopeID(ctx)
	if err != nil {
		return nil, err
	}
	progress, err := app.tasks.SummarizeProductTaskProgress(ctx, store.ProductTaskProgressParams{
		ScopeID:   scopeID,
		ProductID: productID,
		Scope:     store.ProductTaskScope{Kind: store.ProductTaskScopeMilestone, ContainerID: milestoneID},
	})
	if err != nil {
		return nil, err
	}
	byContainer := make(map[uuid.UUID]store.ContainerTaskProgress, len(progress.Containers))
	for _, c := range progress.Containers {
		if c.Milepebble != nil {
			byContainer[c.Milepebble.ID] = c
		}
	}
	return byContainer, nil
}

// milestoneDetailCrumbsOf links to the parent milestone when viewing a cut.
func milestoneDetailCrumbsOf(product pages.ProductHeader, pid uuid.UUID, c taskContainer) []pages.MilestoneCrumb {
	crumbs := make([]pages.MilestoneCrumb, 0, 4)
	if product.Name != "" {
		crumbs = append(crumbs, pages.MilestoneCrumb{Label: product.Name, Href: product.Href})
	}
	crumbs = append(crumbs, pages.MilestoneCrumb{Label: "Milestones", Href: milestonesPath(pid)})
	if c.ParentID != uuid.Nil {
		crumbs = append(crumbs, pages.MilestoneCrumb{Label: c.ParentName, Href: milestoneDetailHref(pid, c.ParentID)})
	}
	return append(crumbs, pages.MilestoneCrumb{Label: c.Name})
}

func (app *App) renderMilestoneDetailProblem(w http.ResponseWriter, r *http.Request, product store.Product, status int, detail string) {
	problem := pages.StatusPage{Title: "Not found", Detail: detail}
	if status == http.StatusInternalServerError {
		problem.Title = "Could not load milestones"
	}
	if product.ID != uuid.Nil {
		problem.BackHref = milestonesPath(product.ID)
		problem.BackText = "Back to milestones"
	}
	app.renderContainerDetail(w, r, pages.MilestoneDetailPage{Title: problem.Title, Problem: &problem}, status)
}
