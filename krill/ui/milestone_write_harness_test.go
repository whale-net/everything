package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
)

// Delivery write test harness shared by status reporting and shipment. It
// wires one signed-in operator, the signed-in fake api, the real detail and
// write routes, and in-memory reads whose state the fake api mutates so a
// refresh can observe the write it just accepted.

type deliveryWritePair struct {
	shipped   slice.Document
	unshipped slice.Document
}

type deliveryWriteEnv struct {
	Mux    *http.ServeMux
	App    *App
	API    *fakeAPI
	Cookie *http.Cookie
	Iss    string
	Sub    string

	ProductID   uuid.UUID
	MilestoneID uuid.UUID
	ParentID    uuid.UUID
	PebbleID    uuid.UUID

	mu         sync.Mutex
	products   []store.Product
	listing    slice.DeliveryListing
	history    map[uuid.UUID][]store.MilestoneStatusEvent
	breakdowns map[uuid.UUID]deliveryWritePair

	productsErr   error
	listingErr    error
	historyErr    error
	breakdownErrs map[uuid.UUID]error
	tasksErr      error
}

func newDeliveryWriteEnv(t *testing.T) *deliveryWriteEnv {
	t.Helper()
	api := newFakeAPI(t)
	app, cookie, issuer, sub := newWorkspaceOperator(t, api.server.URL)

	productID := uuid.New()
	milestoneID := uuid.New()
	parentID := uuid.New()
	pebbleID := uuid.New()
	product := store.Product{ID: productID, Name: "krill"}

	env := &deliveryWriteEnv{
		App:         app,
		API:         api,
		Cookie:      cookie,
		Iss:         issuer,
		Sub:         sub,
		ProductID:   productID,
		MilestoneID: milestoneID,
		ParentID:    parentID,
		PebbleID:    pebbleID,
		products:    []store.Product{product},
		listing: slice.DeliveryListing{
			Milestones: []slice.MilestoneListingEntry{
				{ID: milestoneID, Name: "M6 UI facelift", Status: store.MilestoneStatusPlanned, Position: 1},
				{
					ID: parentID, Name: "M7 Console reads", Status: store.MilestoneStatusPlanned, Position: 2,
					Milepebbles: []slice.MilepebbleListingEntry{
						{ID: pebbleID, Name: "P1 Workspace shell", Status: store.MilestoneStatusPlanned},
					},
				},
			},
		},
		history:       map[uuid.UUID][]store.MilestoneStatusEvent{},
		breakdowns:    map[uuid.UUID]deliveryWritePair{},
		breakdownErrs: map[uuid.UUID]error{},
	}
	app.spec = env
	app.tasks = &deliveryWriteTasks{env: env}

	env.Mux = http.NewServeMux()
	env.Mux.HandleFunc("GET /products/{pid}/milestones/{mid}", app.readerRoute(app.handleProductMilestoneDetail))
	env.Mux.HandleFunc("GET /products/{pid}/milestones/{mid}/status-history", app.readerRoute(app.handleProductMilestoneStatusHistory))
	env.Mux.HandleFunc("POST /products/{pid}/milestones/{mid}/status", app.operatorRoute(app.handleContainerStatus))
	api.onRequest(env.respondAPI)
	return env
}

func (e *deliveryWriteEnv) pagePath(containerID uuid.UUID) string {
	return milestoneDetailHref(e.ProductID, containerID)
}

func (e *deliveryWriteEnv) statusPath(containerID uuid.UUID) string {
	return containerStatusPath(e.ProductID, containerID)
}

// respondAPI is the signed-in fake api's default delivery responder: it
// mutates the in-memory reads the way api persists the accepted write.
func (e *deliveryWriteEnv) respondAPI(req recordedRequest) (int, string) {
	if req.Path == "/sessions/init" {
		return 0, ""
	}
	if id, ok := pathContainerAction(req.Path, "status"); ok {
		var body struct {
			Status string  `json:"status"`
			Note   *string `json:"note"`
		}
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return http.StatusBadRequest, `{"error":"invalid request body"}`
		}
		created, found := e.applyStatusTransition(id, store.MilestoneStatus(body.Status), body.Note)
		if !found {
			return http.StatusConflict, `{"error":"container not found"}`
		}
		if !created {
			return http.StatusOK, `{"id":""}`
		}
		return http.StatusCreated, fmt.Sprintf(`{"id":%q}`, uuid.NewString())
	}
	if id, ok := pathContainerAction(req.Path, "shipped"); ok {
		var body struct {
			EntityID string  `json:"entity_id"`
			Note     *string `json:"note"`
		}
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return http.StatusBadRequest, `{"error":"invalid request body"}`
		}
		entityID, err := uuid.Parse(body.EntityID)
		if err != nil || !e.applyShipmentWrite(id, entityID) {
			return http.StatusConflict, `{"error":"entity is not delivered by this container"}`
		}
		return http.StatusOK, fmt.Sprintf(`{"id":%q}`, id.String())
	}
	return 0, ""
}

func pathContainerAction(path, action string) (uuid.UUID, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 3 || parts[0] != "milestones" || parts[2] != action {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}

// setStatusLocked finds the container and changes its status.
func (e *deliveryWriteEnv) setStatusLocked(id uuid.UUID, status store.MilestoneStatus) bool {
	for i := range e.listing.Milestones {
		m := &e.listing.Milestones[i]
		if m.ID == id {
			m.Status = status
			return true
		}
		for j := range m.Milepebbles {
			if m.Milepebbles[j].ID == id {
				m.Milepebbles[j].Status = status
				return true
			}
		}
	}
	return false
}

// applyStatusTransition lets the fake api accept a real transition and record
// its status-history event, or answer the self-transition no-op with no event.
func (e *deliveryWriteEnv) applyStatusTransition(id uuid.UUID, status store.MilestoneStatus, note *string) (created, found bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.hasContainerLocked(id) {
		return false, false
	}
	if e.containerStatusLocked(id) == status {
		return false, true
	}
	e.setStatusLocked(id, status)
	e.history[id] = append(e.history[id], store.MilestoneStatusEvent{
		ID:                  uuid.New(),
		MilestoneID:         id,
		Status:              status,
		Note:                note,
		CreatedAt:           time.Now().UTC(),
		CreatedByActing:     store.Subject{Iss: e.Iss, Sub: e.Sub, Kind: store.SubjectKindHuman},
		CreatedByOnBehalfOf: store.Subject{Iss: e.Iss, Sub: e.Sub, Kind: store.SubjectKindHuman},
	})
	return true, true
}

func (e *deliveryWriteEnv) hasContainerLocked(id uuid.UUID) bool {
	return e.containerStatusLocked(id) != ""
}

func (e *deliveryWriteEnv) containerStatusLocked(id uuid.UUID) store.MilestoneStatus {
	for _, m := range e.listing.Milestones {
		if m.ID == id {
			return m.Status
		}
		for _, mp := range m.Milepebbles {
			if mp.ID == id {
				return mp.Status
			}
		}
	}
	return ""
}

func (e *deliveryWriteEnv) containerNameLocked(id uuid.UUID) string {
	for _, m := range e.listing.Milestones {
		if m.ID == id {
			return m.Name
		}
		for _, mp := range m.Milepebbles {
			if mp.ID == id {
				return mp.Name
			}
		}
	}
	return ""
}

func (e *deliveryWriteEnv) applyShipmentWrite(containerID, entityID uuid.UUID) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	pair, ok := e.breakdowns[containerID]
	if !ok {
		return false
	}
	var moved bool
	filtered := pair.unshipped.Features[:0]
	for _, f := range pair.unshipped.Features {
		if f.ID == entityID {
			pair.shipped.Features = append(pair.shipped.Features, f)
			moved = true
			continue
		}
		filtered = append(filtered, f)
	}
	pair.unshipped.Features = filtered
	filteredReq := pair.unshipped.Requirements[:0]
	for _, r := range pair.unshipped.Requirements {
		if r.ID == entityID {
			pair.shipped.Requirements = append(pair.shipped.Requirements, r)
			moved = true
			continue
		}
		filteredReq = append(filteredReq, r)
	}
	pair.unshipped.Requirements = filteredReq
	if !moved {
		return false
	}
	e.breakdowns[containerID] = pair
	return true
}

// ── state helpers used by tests ─────────────────────────────────────────────

func (e *deliveryWriteEnv) setStatus(id uuid.UUID, status store.MilestoneStatus) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.setStatusLocked(id, status)
}

func (e *deliveryWriteEnv) statusOf(id uuid.UUID) store.MilestoneStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.containerStatusLocked(id)
}

func (e *deliveryWriteEnv) setHistory(id uuid.UUID, events []store.MilestoneStatusEvent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.history[id] = append([]store.MilestoneStatusEvent(nil), events...)
}

func (e *deliveryWriteEnv) historyOf(id uuid.UUID) []store.MilestoneStatusEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]store.MilestoneStatusEvent(nil), e.history[id]...)
}

func (e *deliveryWriteEnv) setListingErr(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.listingErr = err
}

func (e *deliveryWriteEnv) setHistoryErr(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.historyErr = err
}

func (e *deliveryWriteEnv) setBreakdownErr(id uuid.UUID, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.breakdownErrs[id] = err
}

func (e *deliveryWriteEnv) setTasksErr(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tasksErr = err
}

func (e *deliveryWriteEnv) setBreakdown(id uuid.UUID, shipped, unshipped slice.Document) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.breakdowns[id] = deliveryWritePair{shipped: shipped, unshipped: unshipped}
}

func (e *deliveryWriteEnv) breakdownOf(id uuid.UUID) deliveryWritePair {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.breakdowns[id]
}

// ── specReadClient ─────────────────────────────────────────────────────────

func (e *deliveryWriteEnv) ProductSlice(context.Context, uuid.UUID) (slice.Document, error) {
	return slice.Document{}, nil
}

func (e *deliveryWriteEnv) Personas(context.Context, uuid.UUID) ([]store.Persona, error) {
	return nil, nil
}

func (e *deliveryWriteEnv) NonGoals(context.Context, uuid.UUID) ([]store.NonGoal, error) {
	return nil, nil
}

func (e *deliveryWriteEnv) Delivery(_ context.Context, productID uuid.UUID, _ []store.MilestoneStatus) (slice.DeliveryListing, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.listingErr != nil {
		return slice.DeliveryListing{}, e.listingErr
	}
	if productID != e.ProductID {
		return slice.DeliveryListing{}, store.ErrNotFound
	}
	return e.listing, nil
}

func (e *deliveryWriteEnv) DeliveryBreakdown(_ context.Context, containerID uuid.UUID) (slice.Document, slice.Document, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.breakdownErrs[containerID]; err != nil {
		return slice.Document{}, slice.Document{}, err
	}
	pair := e.breakdowns[containerID]
	return pair.shipped, pair.unshipped, nil
}

func (e *deliveryWriteEnv) StatusHistory(_ context.Context, containerID uuid.UUID) ([]store.MilestoneStatusEvent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.historyErr != nil {
		return nil, e.historyErr
	}
	return append([]store.MilestoneStatusEvent(nil), e.history[containerID]...), nil
}

func (e *deliveryWriteEnv) Product(_ context.Context, productID uuid.UUID) (store.Product, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range e.products {
		if p.ID == productID {
			return p, nil
		}
	}
	return store.Product{}, store.ErrNotFound
}

func (e *deliveryWriteEnv) Products(context.Context) ([]store.Product, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.productsErr != nil {
		return nil, e.productsErr
	}
	return append([]store.Product(nil), e.products...), nil
}

var _ specReadClient = (*deliveryWriteEnv)(nil)

// ── task reads the detail page and shell need ──────────────────────────────

type deliveryWriteTasks struct {
	store.TaskStore
	env *deliveryWriteEnv
}

func (t *deliveryWriteTasks) SummarizeProductTaskProgress(_ context.Context, params store.ProductTaskProgressParams) (store.ProductTaskProgress, error) {
	t.env.mu.Lock()
	defer t.env.mu.Unlock()
	if t.env.tasksErr != nil {
		return store.ProductTaskProgress{}, t.env.tasksErr
	}
	id := params.Scope.ContainerID
	name := t.env.containerNameLocked(id)
	status := t.env.containerStatusLocked(id)
	row := store.ContainerTaskProgress{
		Milestone: store.ProductTaskMilestoneRef{ID: id, Name: name, Status: status},
		PerLane:   store.TaskLaneCounts{Done: 1, Implementation: 1},
	}
	if params.Scope.Kind == store.ProductTaskScopeMilepebble {
		row.Milestone = store.ProductTaskMilestoneRef{ID: params.ProductID, Name: "parent", Status: status}
		row.Milepebble = &store.ProductTaskMilepebbleRef{ID: id, Name: name, Status: status}
	}
	return store.ProductTaskProgress{ProductID: params.ProductID, Containers: []store.ContainerTaskProgress{row}}, nil
}

func (t *deliveryWriteTasks) ListEscalatedTasks(context.Context, store.ListEscalatedTasksParams) (store.Page[store.EscalatedTaskRow], error) {
	return store.Page[store.EscalatedTaskRow]{}, nil
}

func (t *deliveryWriteTasks) CountEscalatedTasks(context.Context, store.ListEscalatedTasksParams) (int, error) {
	return 0, nil
}

func (t *deliveryWriteTasks) ListClaimedTasks(context.Context, store.ListClaimedTasksParams) (store.Page[store.ClaimedTaskRow], error) {
	return store.Page[store.ClaimedTaskRow]{}, nil
}

// deliveryWriteGet fetches a detail page with the operator's cookie.
func deliveryWriteGet(mux *http.ServeMux, target string, hx bool, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func deliveryWriteWrites(api *fakeAPI) []recordedRequest {
	var writes []recordedRequest
	for _, req := range api.recorded() {
		if req.Path != "/sessions/init" {
			writes = append(writes, req)
		}
	}
	return writes
}

var errDeliveryReadFailed = errors.New("fixture read failed")
