// Coverage for the selected container's direct progress (FR2): status, direct
// tasks and directly associated unshipped items shown independently, with
// disagreements flagged and failed reads never rendered as zero or complete.
package main

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

func progressContainer(status store.MilestoneStatus) taskContainer {
	return taskContainer{
		ID:     uuid.MustParse("c1c1c1c1-1111-1111-1111-111111111111"),
		Name:   "M17 direct progress",
		Kind:   string(store.MilestoneKindMilestone),
		Status: status,
	}
}

func progressReads(done, total int, b *pages.DeliveryBreakdown) milestoneRailReads {
	return milestoneRailReads{
		Progress: milestoneProgressRow(progressContainer(store.MilestoneStatusInProgress).ID, done, total),
		Delivery: b,
	}
}

func progressBreakdown(shipped, unshipped int) *pages.DeliveryBreakdown {
	b := &pages.DeliveryBreakdown{}
	for i := 0; i < shipped; i++ {
		b.Shipped = append(b.Shipped, pages.DeliveryEntity{
			Label: "C" + strconv.Itoa(i+1) + " -- shipped",
			ID:    uuid.New().String(),
			Kind:  "Feature",
		})
	}
	for i := 0; i < unshipped; i++ {
		b.Unshipped = append(b.Unshipped, pages.DeliveryEntity{
			Label: "FR -- unshipped " + strconv.Itoa(i+1),
			ID:    uuid.New().String(),
			Kind:  "Requirement",
		})
	}
	return b
}

func progressRailHTML(t *testing.T, p containerProgress) string {
	t.Helper()
	return mustRenderComponent(pages.MilestoneDetail(pages.MilestoneDetailPage{
		Title:  "M17 direct progress",
		Status: p.Status,
		Rail: pages.MilestoneRail{
			Status:         p.Status,
			Unshipped:      p.Unshipped,
			UnshippedTotal: p.UnshippedTotal,
			UnshippedError: p.UnshippedError,
		},
	}))
}

// TestContainerProgressOfDirectCountsAreIndependent: the reported status, the
// direct tasks and the unshipped association are three separate facts.
func TestContainerProgressOfDirectCountsAreIndependent(t *testing.T) {
	c := progressContainer(store.MilestoneStatusPartiallyComplete)
	p := containerProgressOf(c, progressReads(2, 5, progressBreakdown(2, 3)))

	assert.Equal(t, string(store.MilestoneStatusPartiallyComplete), p.Status)
	assert.Equal(t, 2, p.Tasks.Done)
	assert.Equal(t, 5, p.Tasks.Total)
	assert.Equal(t, 3, p.Unshipped)
	assert.Equal(t, 5, p.UnshippedTotal)
	assert.Empty(t, p.UnshippedError)
	assert.Empty(t, p.TasksAllDoneWarning, "mixed progress is not a disagreement")
}

// TestContainerProgressOfDoesNotSumChildRows: a cut parent with only child
// work reports its own read, never an invented sum of its children.
func TestContainerProgressOfDoesNotSumChildRows(t *testing.T) {
	parentID := uuid.MustParse("c2c2c2c2-2222-2222-2222-222222222222")
	parent := taskContainer{ID: parentID, Name: "parent", Kind: string(store.MilestoneKindMilestone), Status: store.MilestoneStatusInProgress}
	reads := milestoneRailReads{
		Progress: milestoneProgressRow(parentID, 0, 0),
		Delivery: progressBreakdown(1, 1),
	}
	child := milestonePebbleProgressRow(3, 5)
	// The child's own figures exist in the read's answer, but they are not the
	// parent's direct figures.
	assert.True(t, progressAccountsFor(child, railPebbleID))
	assert.False(t, progressAccountsFor(child, parentID))

	p := containerProgressOf(parent, reads)
	assert.Equal(t, 0, p.Tasks.Total, "the parent's direct total is its own read, not the child's")
	assert.Equal(t, 0, p.Tasks.Done)
}

// TestContainerProgressOfCancelledTasksDoNotCountAsIncomplete: a cancelled
// task that never reached Done is not outstanding work, matching
// store.CancelledTaskCounting, so it does not block "all tasks are done".
func TestContainerProgressOfCancelledTasksDoNotCountAsIncomplete(t *testing.T) {
	c := progressContainer(store.MilestoneStatusInProgress)
	row := store.ContainerTaskProgress{
		Milestone: store.ProductTaskMilestoneRef{ID: c.ID},
		PerLane:   store.TaskLaneCounts{Done: 1, Implementation: 1},
		Cancelled: 1,
	}
	p := containerProgressOf(c, milestoneRailReads{
		Progress: row,
		Delivery: progressBreakdown(0, 1),
	})
	assert.Equal(t, 1, p.Tasks.Done)
	assert.Equal(t, 2, p.Tasks.Total, "only outstanding tasks count in the total")
	assert.Empty(t, p.TasksAllDoneWarning, "1 of 2 done is not all tasks done")

	completed := store.ContainerTaskProgress{
		Milestone: store.ProductTaskMilestoneRef{ID: c.ID},
		PerLane:   store.TaskLaneCounts{Done: 1},
		Cancelled: 1,
	}
	p = containerProgressOf(c, milestoneRailReads{
		Progress: completed,
		Delivery: progressBreakdown(0, 1),
	})
	assert.Equal(t, 1, p.Tasks.Done)
	assert.Equal(t, 1, p.Tasks.Total, "a cancelled incomplete task leaves the total alone")
	assert.Contains(t, p.TasksAllDoneWarning, "All tasks are done")
}

// TestContainerProgressOfWarnsWhenAllTasksDoneButItemsRemain: the exact
// disagreement the FR names.
func TestContainerProgressOfWarnsWhenAllTasksDoneButItemsRemain(t *testing.T) {
	p := containerProgressOf(progressContainer(store.MilestoneStatusInProgress),
		progressReads(4, 4, progressBreakdown(1, 2)))

	require.NotEmpty(t, p.TasksAllDoneWarning)
	assert.Contains(t, p.TasksAllDoneWarning, "All tasks are done")
	assert.Contains(t, p.TasksAllDoneWarning, "2 associated items remain unshipped")

	single := containerProgressOf(progressContainer(store.MilestoneStatusInProgress),
		progressReads(4, 4, progressBreakdown(1, 1)))
	assert.Contains(t, single.TasksAllDoneWarning, "1 associated item remains unshipped")
}

// TestContainerProgressOfDistinguishesNoScopeAllShippedAndFailure: zero,
// complete and unreadable are three different answers.
func TestContainerProgressOfDistinguishesNoScopeAllShippedAndFailure(t *testing.T) {
	noScope := containerProgressOf(progressContainer(store.MilestoneStatusInProgress),
		progressReads(0, 0, progressBreakdown(0, 0)))
	assert.Empty(t, noScope.UnshippedError)
	assert.Equal(t, 0, noScope.UnshippedTotal)
	assert.Contains(t, progressRailHTML(t, noScope), "No assigned scope")

	allShipped := containerProgressOf(progressContainer(store.MilestoneStatusInProgress),
		progressReads(0, 0, progressBreakdown(3, 0)))
	assert.Empty(t, allShipped.UnshippedError)
	assert.Equal(t, 0, allShipped.Unshipped)
	assert.Equal(t, 3, allShipped.UnshippedTotal)
	assert.Contains(t, progressRailHTML(t, allShipped), "All assigned items shipped")

	failed := containerProgressOf(progressContainer(store.MilestoneStatusInProgress),
		progressReads(2, 5, &pages.DeliveryBreakdown{Error: "delivered scope could not be read"}))
	assert.Equal(t, "delivered scope could not be read", failed.UnshippedError)
	assert.Empty(t, failed.TasksAllDoneWarning, "an unreadable breakdown cannot be a completion warning")
	assert.Contains(t, progressRailHTML(t, failed), "delivered scope could not be read")
}

// TestContainerProgressOfMissingProgressOrBreakdownNeverLooksLikeZero:
// each read fails alone and the other keeps its figures.
func TestContainerProgressOfMissingProgressOrBreakdownNeverLooksLikeZero(t *testing.T) {
	c := progressContainer(store.MilestoneStatusInProgress)
	brokenProgress := containerProgressOf(c, milestoneRailReads{
		ProgressErr: assert.AnError,
		Delivery:    progressBreakdown(1, 2),
	})
	assert.NotEmpty(t, brokenProgress.Tasks.ProgressError)
	assert.Equal(t, 2, brokenProgress.Unshipped, "the delivery read still answers")
	assert.Equal(t, 3, brokenProgress.UnshippedTotal)

	brokenDelivery := containerProgressOf(c, milestoneRailReads{
		Progress: milestoneProgressRow(c.ID, 2, 2),
		Delivery: &pages.DeliveryBreakdown{Error: "breakdown unreadable"},
	})
	assert.Equal(t, 2, brokenDelivery.Tasks.Done)
	assert.Empty(t, brokenDelivery.Tasks.ProgressError)
	assert.NotEmpty(t, brokenDelivery.UnshippedError)
	assert.Empty(t, brokenDelivery.TasksAllDoneWarning,
		"an unreadable unshipped list must not claim items remain")
}

// TestContainerProgressOfPreservesStatusDisagreement: the existing
// partially-complete-with-nothing-outstanding warning is not lost.
func TestContainerProgressOfPreservesStatusDisagreement(t *testing.T) {
	b := progressBreakdown(2, 0)
	b.StatusDisagrees = true
	p := containerProgressOf(progressContainer(store.MilestoneStatusPartiallyComplete),
		progressReads(0, 0, b))
	assert.True(t, p.StatusDisagrees)
}

// TestContainerProgressOfLongListsKeepFullCounts: a long shipped list does
// not truncate the direct counts and the unshipped items remain first.
func TestContainerProgressOfLongListsKeepFullCounts(t *testing.T) {
	b := progressBreakdown(60, 45)
	p := containerProgressOf(progressContainer(store.MilestoneStatusInProgress),
		progressReads(0, 0, b))
	assert.Equal(t, 45, p.Unshipped)
	assert.Equal(t, 105, p.UnshippedTotal)

	html := cardHTML(t, b)
	unshipped := indexOfMarker(t, html, `data-krill="milestone-delivery-unshipped-table"`)
	shipped := indexOfMarker(t, html, `data-krill="milestone-delivery-shipped-disclosure"`)
	assert.Less(t, unshipped, shipped, "outstanding work comes before shipped records")
	assert.Equal(t, 105, strings.Count(html, `data-krill="milestone-delivery-row"`))
}

// TestMilestoneDeliveryRendersDistinctEmptyStates: no assigned scope and all
// shipped are distinguishable, and the shipped records stay behind a native
// accessible disclosure.
func TestMilestoneDeliveryRendersDistinctEmptyStates(t *testing.T) {
	noScope := cardHTML(t, &pages.DeliveryBreakdown{ReloadPath: "/products/p/milestones/m?tab=delivery"})
	assert.Contains(t, noScope, "milestone-delivery-no-scope")
	assert.Contains(t, noScope, "No items are assigned to this container yet.")

	failed := cardHTML(t, &pages.DeliveryBreakdown{
		Error:      "This container's delivered scope could not be read. See the logs.",
		ReloadPath: "/products/p/milestones/m?tab=delivery",
	})
	assert.Contains(t, failed, "milestone-delivery-error")
	assert.Contains(t, failed, "milestone-delivery-retry")

	allShipped := cardHTML(t, &pages.DeliveryBreakdown{
		Shipped: splitBreakdown().Shipped,
	})
	assert.Contains(t, allShipped, "milestone-delivery-all-shipped")
	assert.Contains(t, allShipped, "All assigned items are shipped.")
	assert.Contains(t, allShipped, "milestone-delivery-shipped-disclosure")
	assert.Contains(t, allShipped, "<details")
	assert.Contains(t, allShipped, "<summary")
}

func progressRouteMux(t *testing.T, breakdown map[uuid.UUID]deliveryPair, containers []store.ContainerTaskProgress) *http.ServeMux {
	t.Helper()
	return progressRouteMuxWithFailures(t, breakdown, nil, containers, nil)
}

func progressRouteMuxWithFailures(t *testing.T, breakdown map[uuid.UUID]deliveryPair, breakdownErr map[uuid.UUID]error, containers []store.ContainerTaskProgress, tasksErr error) *http.ServeMux {
	t.Helper()
	reader := &fakeSpecReader{listing: detailCardListing, breakdown: breakdown, breakdownEr: breakdownErr}
	app := newTestApp(t)
	app.spec = scopedProductsReader{specReadClient: reader, products: []store.Product{milestoneDetailProduct}}
	app.scopes = productScopeScopes{scope: store.Scope{ID: chromeScopeID}}
	app.tasks = &railTasks{containers: containers, err: tasksErr}
	app.designSessions = navStubDesignSessions{}
	mux := http.NewServeMux()
	app.mountShellRoutes(mux)
	return mux
}

// TestMilestoneDetailOverviewShowsDirectProgressThroughTheRoute drives the
// real route and checks the Overview summary's independent values.
func TestMilestoneDetailOverviewShowsDirectProgressThroughTheRoute(t *testing.T) {
	mux := progressRouteMux(t,
		map[uuid.UUID]deliveryPair{
			detailPartialID: {shipped: detailShippedDoc(), unshipped: detailUnshippedDoc()},
		},
		[]store.ContainerTaskProgress{
			milestoneProgressRow(detailPartialID, 2, 4),
		})

	rec := fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialID))
	require.Equal(t, http.StatusOK, rec.Code)
	page := productPageRegion(rec.Body.String())

	require.Contains(t, page, `data-krill="milestone-overview-progress"`)
	status := regionBetween(t, page, `data-krill="milestone-progress-status"`, "</dd>")
	assert.Contains(t, status, "partially complete")
	tasks := regionBetween(t, page, `data-krill="milestone-progress-tasks"`, "</dd>")
	assert.Contains(t, tasks, "2 of 4 done")
	unshipped := regionBetween(t, page, `data-krill="milestone-progress-unshipped"`, "</dd>")
	assert.Contains(t, unshipped, "2 of 4 items unshipped")
	assert.Contains(t, page, "2 of 4 unshipped", "the Delivery tab carries the same count")
}

// TestMilestoneDetailWarnsWhenTasksDoneButItemsRemainThroughTheRoute: the
// warning shows in the Overview and the Delivery card from the same reads.
func TestMilestoneDetailWarnsWhenTasksDoneButItemsRemainThroughTheRoute(t *testing.T) {
	mux := progressRouteMux(t,
		map[uuid.UUID]deliveryPair{
			detailPartialID: {shipped: detailShippedDoc(), unshipped: detailUnshippedDoc()},
		},
		[]store.ContainerTaskProgress{
			milestoneProgressRow(detailPartialID, 3, 3),
		})

	overview := fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialID)).Body.String()
	assert.Contains(t, overview, `data-krill="milestone-progress-tasks-warning"`)
	assert.Contains(t, overview, "All tasks are done, but 2 associated items remain unshipped.")

	delivery := fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialID)+"?tab=delivery").Body.String()
	assert.Contains(t, delivery, `data-krill="milestone-delivery-tasks-warning"`)
	assert.Contains(t, delivery, "All tasks are done, but 2 associated items remain unshipped.")
}

// TestMilestoneDetailPebbleShowsItsOwnDirectProgress: the child answers with
// its own task row and its own association, not its parent's.
func TestMilestoneDetailPebbleShowsItsOwnDirectProgress(t *testing.T) {
	mux := progressRouteMux(t,
		map[uuid.UUID]deliveryPair{
			detailPartialPeb: {shipped: detailShippedDoc(), unshipped: detailUnshippedDoc()},
		},
		[]store.ContainerTaskProgress{
			milestoneProgressRow(detailPartialID, 9, 9),
			{
				Milestone: store.ProductTaskMilestoneRef{ID: detailPebbleHost, Name: "M10 Console reads"},
				Milepebble: &store.ProductTaskMilepebbleRef{
					ID: detailPartialPeb, Name: "P2 Delivery card", Status: store.MilestoneStatusPartiallyComplete,
				},
				PerLane: store.TaskLaneCounts{Done: 1, Implementation: 2},
			},
		})

	rec := fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialPeb))
	require.Equal(t, http.StatusOK, rec.Code)
	page := productPageRegion(rec.Body.String())

	tasks := regionBetween(t, page, `data-krill="milestone-progress-tasks"`, "</dd>")
	assert.Contains(t, tasks, "1 of 3 done")
	assert.NotContains(t, tasks, "9 of 9 done")
	unshipped := regionBetween(t, page, `data-krill="milestone-progress-unshipped"`, "</dd>")
	assert.Contains(t, unshipped, "2 of 4 items unshipped")
}

// TestMilestoneDetailOverviewDistinguishesNoScopeAndAllShipped: the two
// empty-ish states read differently on the selected view.
func TestMilestoneDetailOverviewDistinguishesNoScopeAndAllShipped(t *testing.T) {
	mux := progressRouteMux(t,
		map[uuid.UUID]deliveryPair{
			detailPartialID: {shipped: slice.Document{}, unshipped: slice.Document{}},
			detailShippedID: {shipped: detailShippedDoc(), unshipped: slice.Document{}},
		},
		[]store.ContainerTaskProgress{
			milestoneProgressRow(detailPartialID, 0, 0),
			milestoneProgressRow(detailShippedID, 0, 0),
		})

	noScope := productPageRegion(fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialID)).Body.String())
	assert.Contains(t, noScope, "No assigned scope")
	assert.Contains(t, noScope, `data-krill="milestone-delivery-count">none<`)

	allShipped := productPageRegion(fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailShippedID)).Body.String())
	assert.Contains(t, allShipped, "All assigned items shipped")
	assert.Contains(t, allShipped, `data-krill="milestone-delivery-count">all shipped<`)
}

// TestMilestoneDetailOverviewKeepsThePartialStatusWarning: the existing
// status/breakdown disagreement warning still renders on the selected view.
func TestMilestoneDetailOverviewKeepsThePartialStatusWarning(t *testing.T) {
	mux := progressRouteMux(t,
		map[uuid.UUID]deliveryPair{
			detailPartialID: {shipped: detailShippedDoc(), unshipped: slice.Document{}},
		},
		[]store.ContainerTaskProgress{
			milestoneProgressRow(detailPartialID, 0, 0),
		})

	page := productPageRegion(fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialID)).Body.String())
	assert.Contains(t, page, `data-krill="milestone-progress-status-warning"`)
	assert.Contains(t, page, "Status and breakdown disagree")
}

// TestMilestoneDetailSharedItemDiffersByContainer: both containers name the
// same entity but each page shows its own association's shipment state.
func TestMilestoneDetailCutParentDirectTasksExcludeChildOnlyWork(t *testing.T) {
	childRow := store.ContainerTaskProgress{
		Milestone: store.ProductTaskMilestoneRef{ID: detailPebbleHost, Name: "M10 Console reads"},
		Milepebble: &store.ProductTaskMilepebbleRef{
			ID: detailPartialPeb, Name: "P2 Delivery card", Status: store.MilestoneStatusPartiallyComplete,
		},
		PerLane: store.TaskLaneCounts{Done: 3, Implementation: 2},
	}
	mux := progressRouteMux(t,
		map[uuid.UUID]deliveryPair{
			detailPebbleHost: {},
			detailPartialPeb: {shipped: detailShippedDoc(), unshipped: detailUnshippedDoc()},
		},
		[]store.ContainerTaskProgress{
			// The store's milestone row covers its whole cut, including child tasks.
			milestoneProgressRow(detailPebbleHost, 3, 5),
			childRow,
		})

	rec := fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPebbleHost))
	require.Equal(t, http.StatusOK, rec.Code)
	page := productPageRegion(rec.Body.String())

	tasks := regionBetween(t, page, `data-krill="milestone-progress-tasks"`, "</dd>")
	assert.Contains(t, tasks, "No tasks yet",
		"a cut parent with only child work has no direct tasks")
	assert.NotContains(t, tasks, "3 of 5 done",
		"the parent's direct figure must not include its milepebble's tasks")

	railTasks := regionBetween(t, page, `data-krill="milestone-properties-tasks"`, "</dd>")
	assert.Contains(t, railTasks, "No tasks yet")
	assert.NotContains(t, railTasks, "3 of 5 done")

	child := regionBetween(t, page, `data-krill="milestone-milepebble-row"`, "</tr>")
	assert.Contains(t, child, "3/5 tasks done",
		"the child still shows its own progress beside the parent")
}

func TestMilestoneDetailOverviewSurvivesUnavailableProgressOrBreakdown(t *testing.T) {
	t.Run("progress unavailable", func(t *testing.T) {
		mux := progressRouteMuxWithFailures(t,
			map[uuid.UUID]deliveryPair{
				detailPartialID: {shipped: detailShippedDoc(), unshipped: detailUnshippedDoc()},
			},
			nil,
			[]store.ContainerTaskProgress{milestoneProgressRow(detailPartialID, 2, 4)},
			assert.AnError)

		page := productPageRegion(fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialID)).Body.String())
		tasks := regionBetween(t, page, `data-krill="milestone-progress-tasks"`, "</dd>")
		assert.Contains(t, tasks, milestonesProgressError)
		assert.NotContains(t, tasks, "done", "a failed progress read is not a count")

		railTasks := regionBetween(t, page, `data-krill="milestone-properties-tasks"`, "</dd>")
		assert.Contains(t, railTasks, milestonesProgressError)

		unshipped := regionBetween(t, page, `data-krill="milestone-progress-unshipped"`, "</dd>")
		assert.Contains(t, unshipped, "2 of 4 items unshipped",
			"the failed progress read leaves the delivery figures intact")
		assert.NotContains(t, page, `data-krill="milestone-progress-tasks-warning"`,
			"an unreadable task row cannot claim all tasks are done")
		assert.Contains(t, page, `data-krill="milestone-delivery-count">2 of 4 unshipped<`)
	})

	t.Run("breakdown unavailable", func(t *testing.T) {
		mux := progressRouteMuxWithFailures(t,
			nil,
			map[uuid.UUID]error{detailPartialID: assert.AnError},
			[]store.ContainerTaskProgress{milestoneProgressRow(detailPartialID, 2, 4)},
			nil)

		page := productPageRegion(fetch(t, mux, milestoneDetailHref(milestoneDetailProductID, detailPartialID)).Body.String())
		tasks := regionBetween(t, page, `data-krill="milestone-progress-tasks"`, "</dd>")
		assert.Contains(t, tasks, "2 of 4 done",
			"the failed breakdown read leaves the task figures intact")

		unshipped := regionBetween(t, page, `data-krill="milestone-progress-unshipped"`, "</dd>")
		assert.Contains(t, unshipped, "delivered scope could not be read. See the logs.")
		assert.NotContains(t, unshipped, "No assigned scope",
			"a failed read is not an empty scope")
		assert.NotContains(t, page, `data-krill="milestone-progress-status-warning"`,
			"an unreadable breakdown cannot raise the status disagreement")
		assert.Contains(t, page, `data-krill="milestone-delivery-count">unreadable<`)
	})
}

func TestContainerProgressOfCancelledLaneSemantics(t *testing.T) {
	c := progressContainer(store.MilestoneStatusInProgress)
	undone := store.ContainerTaskProgress{
		Milestone: store.ProductTaskMilestoneRef{ID: c.ID},
		PerLane:   store.TaskLaneCounts{Implementation: 1},
		Cancelled: 1,
	}
	p := containerProgressOf(c, milestoneRailReads{
		Progress: undone,
		Delivery: progressBreakdown(0, 1),
	})
	assert.Equal(t, 0, p.Tasks.Done)
	assert.Equal(t, 1, p.Tasks.Total)
	assert.Empty(t, p.TasksAllDoneWarning)

	doneWasCancelled := store.ContainerTaskProgress{
		Milestone: store.ProductTaskMilestoneRef{ID: c.ID},
		PerLane:   store.TaskLaneCounts{Done: 2},
		Cancelled: 1,
	}
	p = containerProgressOf(c, milestoneRailReads{
		Progress: doneWasCancelled,
		Delivery: progressBreakdown(0, 1),
	})
	assert.Equal(t, 2, p.Tasks.Done)
	assert.Equal(t, 2, p.Tasks.Total,
		"a task cancelled after completion stays in Done and in the total")
	assert.Contains(t, p.TasksAllDoneWarning, "1 associated item remains unshipped")
}

func TestMilestoneDetailSharedItemDiffersByContainer(t *testing.T) {
	sharedDoc := func() slice.Document { return detailShippedDoc() }
	mux := progressRouteMux(t,
		map[uuid.UUID]deliveryPair{
			detailPartialID: {shipped: sharedDoc(), unshipped: slice.Document{}},
			detailShippedID: {shipped: slice.Document{}, unshipped: sharedDoc()},
		},
		[]store.ContainerTaskProgress{
			milestoneProgressRow(detailPartialID, 0, 1),
			milestoneProgressRow(detailShippedID, 0, 1),
		})

	_, parentRegion := deliveryCardOf(t, mux, detailPartialID)
	_, otherRegion := deliveryCardOf(t, mux, detailShippedID)

	assert.Contains(t, deliveryTableHTML(t, parentRegion, "shipped"), detailShippedFeature.String()[:8])
	assert.Nil(t, deliveryTableNode(t, otherRegion, "shipped"),
		"the other association's shipped table does not exist")
	assert.Contains(t, deliveryTableHTML(t, otherRegion, "unshipped"), detailShippedFeature.String()[:8])
	assert.Nil(t, deliveryTableNode(t, parentRegion, "unshipped"),
		"the first association's unshipped list is empty")
}
