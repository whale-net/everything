package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

func newShipmentWriteEnv(t *testing.T) *deliveryWriteEnv {
	t.Helper()
	env := newDeliveryWriteEnv(t)
	env.Mux.HandleFunc("POST "+productPathPrefix+milestonesSuffix+"/{mid}/items/{entityID}/ship",
		env.App.operatorRoute(env.App.handleContainerShipment))
	return env
}

func shipmentTestFeature(id uuid.UUID, number int, name string) slice.FeatureEntity {
	return slice.FeatureEntity{
		EntityRef:     slice.EntityRef{ID: id},
		Name:          name,
		DisplayNumber: number,
	}
}

func shipmentTestRequirement(id uuid.UUID, kind, name string) slice.RequirementEntity {
	return slice.RequirementEntity{
		EntityRef: slice.EntityRef{ID: id},
		Kind:      kind,
		Name:      name,
	}
}

func shipmentDoc(features ...slice.FeatureEntity) slice.Document {
	return slice.Document{Features: features}
}

func shipmentUnshippedDoc(items ...any) slice.Document {
	doc := slice.Document{}
	for _, item := range items {
		switch v := item.(type) {
		case slice.FeatureEntity:
			doc.Features = append(doc.Features, v)
		case slice.RequirementEntity:
			doc.Requirements = append(doc.Requirements, v)
		}
	}
	return doc
}

func shipmentDetailBody(t *testing.T, env *deliveryWriteEnv, containerID uuid.UUID, query string, hx bool) string {
	t.Helper()
	rec := deliveryWriteGet(env.Mux, env.pagePath(containerID)+query, hx, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return rec.Body.String()
}

func shipmentFormHTML(t *testing.T, body string, entityID uuid.UUID) string {
	t.Helper()
	marker := `id="shipment-form-` + entityID.String() + `"`
	i := strings.Index(body, marker)
	require.GreaterOrEqual(t, i, 0, "the item's shipment form must be rendered")
	start := strings.LastIndex(body[:i], "<form")
	require.GreaterOrEqual(t, start, 0)
	rest := body[start:]
	end := strings.Index(rest, "</form>")
	require.Greater(t, end, 0)
	return rest[:end]
}

func shipmentFormValues(t *testing.T, body string, entityID uuid.UUID) (token, action string) {
	t.Helper()
	form := shipmentFormHTML(t, body, entityID)
	tokenPat := `name="workspace_intent" value="`
	if i := strings.Index(form, tokenPat); i >= 0 {
		rest := form[i+len(tokenPat):]
		if j := strings.Index(rest, `"`); j >= 0 {
			token = rest[:j]
		}
	}
	actionPat := `action="`
	if i := strings.Index(form, actionPat); i >= 0 {
		rest := form[i+len(actionPat):]
		if j := strings.Index(rest, `"`); j >= 0 {
			action = rest[:j]
		}
	}
	return token, action
}

func shipmentForm(token string, confirm bool) url.Values {
	form := url.Values{"workspace_intent": {token}}
	if confirm {
		form.Set("confirm", "1")
	}
	return form
}

func shipmentPost(env *deliveryWriteEnv, containerID, entityID uuid.UUID, form url.Values, hx bool) *httptest.ResponseRecorder {
	return postWorkspaceForm(env.Mux, containerShipmentPath(env.ProductID, containerID, entityID), form, hx, env.Cookie)
}

func shipmentRawPost(env *deliveryWriteEnv, target string, form url.Values, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", workspaceTestOrigin)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(env.Cookie)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	env.Mux.ServeHTTP(rec, req)
	return rec
}

func shipmentWrites(env *deliveryWriteEnv) []recordedRequest {
	return deliveryWriteWrites(env.API)
}

func shipmentSetup(t *testing.T, containerID uuid.UUID, status store.MilestoneStatus, itemID uuid.UUID) *deliveryWriteEnv {
	t.Helper()
	env := newShipmentWriteEnv(t)
	if containerID == uuid.Nil {
		containerID = env.MilestoneID
	}
	env.setStatus(containerID, status)
	env.setBreakdown(containerID, slice.Document{}, shipmentDoc(shipmentTestFeature(itemID, 7, "Delivery card")))
	return env
}

func TestContainerShipmentFormOffersOnlyEligibleUnshippedOperatorRows(t *testing.T) {
	itemShipped := uuid.New()
	itemUnshipped := uuid.New()
	for _, status := range []store.MilestoneStatus{
		store.MilestoneStatusInProgress,
		store.MilestoneStatusPartiallyComplete,
	} {
		t.Run(string(status), func(t *testing.T) {
			env := newShipmentWriteEnv(t)
			env.setStatus(env.MilestoneID, status)
			env.setBreakdown(env.MilestoneID,
				shipmentDoc(shipmentTestFeature(itemShipped, 4, "Milestones table")),
				shipmentDoc(shipmentTestFeature(itemUnshipped, 7, "Delivery card")))

			body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
			form := shipmentFormHTML(t, body, itemUnshipped)

			assert.Contains(t, form, `method="post"`)
			assert.Contains(t, form, `action="`+containerShipmentPath(env.ProductID, env.MilestoneID, itemUnshipped)+`"`)
			assert.Contains(t, form, `hx-target="#`+pages.MilestoneDetailAnchor+`"`)
			assert.Contains(t, form, `hx-swap="outerHTML"`)
			assert.Contains(t, form, `hx-indicator="#shipment-submit-`+itemUnshipped.String()+`"`)
			assert.Contains(t, form, `hx-disable="#shipment-submit-`+itemUnshipped.String()+`"`)
			assert.Contains(t, form, `hx-sync="this:drop"`)
			assert.NotContains(t, form, "hx-confirm")
			assert.Contains(t, form, `name="confirm" value="1" required`)
			assert.Contains(t, form, `class="checkbox"`)
			assert.NotContains(t, form, `checkbox-sm`, "required confirmations use the default checkbox size")
			assert.Contains(t, form, "C7 -- Delivery card")
			assert.Contains(t, form, "M6 UI facelift")
			assert.Contains(t, form, "cannot be undone")
			assert.Contains(t, form, "Only this container")
			assert.Contains(t, form, "shipment record changes")
			for _, typed := range []string{
				`name="product_id"`, `name="container_id"`, `name="milestone_id"`, `name="milepebble_id"`, `name="entity_id"`,
			} {
				assert.NotContains(t, form, typed, "operators never type or send raw identifiers")
			}
			assert.Contains(t, body, `>Action</th>`)
			assert.NotContains(t, body, `id="shipment-form-`+itemShipped.String()+`"`,
				"a shipped item offers no shipment control")
		})
	}

	t.Run("ineligible statuses", func(t *testing.T) {
		for _, status := range []store.MilestoneStatus{
			store.MilestoneStatusNotStarted,
			store.MilestoneStatusInDesign,
			store.MilestoneStatusDesigned,
			store.MilestoneStatusPlanned,
			store.MilestoneStatusShipped,
			store.MilestoneStatusAbandoned,
		} {
			env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusPlanned, itemUnshipped)
			env.setStatus(env.MilestoneID, status)
			body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
			assert.NotContains(t, body, `data-krill="item-shipment-form"`, string(status))
			assert.NotContains(t, body, `id="shipment-form-`+itemUnshipped.String()+`"`, string(status))
		}
	})

	t.Run("reader sees no shipment controls", func(t *testing.T) {
		env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemUnshipped)
		env.App.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
		body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
		assert.NotContains(t, body, `data-krill="item-shipment"`)
		assert.NotContains(t, body, `data-krill="item-shipment-form"`)
		assert.NotContains(t, body, `>Action</th>`)
	})

	t.Run("only the selected container's rows", func(t *testing.T) {
		env := newShipmentWriteEnv(t)
		env.setStatus(env.PebbleID, store.MilestoneStatusInProgress)
		env.setBreakdown(env.PebbleID, slice.Document{}, shipmentDoc(shipmentTestFeature(itemUnshipped, 7, "Delivery card")))
		body := shipmentDetailBody(t, env, env.PebbleID, "?tab=delivery", true)
		assert.Contains(t, shipmentFormHTML(t, body, itemUnshipped), "P1 Workspace shell")
		assert.Contains(t, body, `data-krill-container-kind="milepebble"`)
	})
}

func TestContainerShipmentHappyPathsMilestoneAndMilepebble(t *testing.T) {
	for _, kind := range []struct {
		name string
		id   func(*deliveryWriteEnv) uuid.UUID
		tag  string
	}{
		{"milestone", func(e *deliveryWriteEnv) uuid.UUID { return e.MilestoneID }, "M6 UI facelift"},
		{"milepebble", func(e *deliveryWriteEnv) uuid.UUID { return e.PebbleID }, "P1 Workspace shell"},
	} {
		t.Run(kind.name+"/htmx", func(t *testing.T) {
			itemID := uuid.New()
			env := newShipmentWriteEnv(t)
			id := kind.id(env)
			env.setStatus(id, store.MilestoneStatusPartiallyComplete)
			env.setBreakdown(id, slice.Document{}, shipmentDoc(shipmentTestFeature(itemID, 7, "Delivery card")))

			body := shipmentDetailBody(t, env, id, "?tab=delivery", true)
			token, action := shipmentFormValues(t, body, itemID)
			require.NotEmpty(t, token)
			assert.Equal(t, containerShipmentPath(env.ProductID, id, itemID), action)

			rec := shipmentPost(env, id, itemID, shipmentForm(token, true), true)
			require.Equal(t, http.StatusOK, rec.Code)
			out := rec.Body.String()
			assert.Contains(t, out, `id="`+pages.MilestoneDetailAnchor+`"`)
			assert.NotContains(t, out, "<html")
			assert.Contains(t, out, "Marked C7 -- Delivery card shipped on "+kind.tag+".")
			assert.Contains(t, out, "All assigned items shipped")
			assert.Contains(t, out, `data-krill="milestone-delivery-all-shipped"`)
			assert.Contains(t, out, `data-krill="milestone-properties-unshipped"`)
			assert.NotContains(t, out, `id="shipment-form-`+itemID.String()+`"`)

			writes := shipmentWrites(env)
			require.Len(t, writes, 1)
			assert.Equal(t, http.MethodPost, writes[0].Method)
			assert.Equal(t, "/milestones/"+id.String()+"/shipped", writes[0].Path)
			var decoded map[string]any
			require.NoError(t, json.Unmarshal(writes[0].Body, &decoded))
			assert.Equal(t, map[string]any{"entity_id": itemID.String()}, decoded)
			assert.Equal(t, store.MilestoneStatusPartiallyComplete, env.statusOf(id))
			pair := env.breakdownOf(id)
			require.Len(t, pair.shipped.Features, 1)
			assert.Equal(t, itemID, pair.shipped.Features[0].ID)
			assert.Empty(t, pair.unshipped.Features)
		})
	}

	t.Run("no-JS redirect", func(t *testing.T) {
		itemID := uuid.New()
		env := newShipmentWriteEnv(t)
		env.setStatus(env.MilestoneID, store.MilestoneStatusInProgress)
		env.setBreakdown(env.MilestoneID, slice.Document{}, shipmentDoc(shipmentTestFeature(itemID, 7, "Delivery card")))
		body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", false)
		token, _ := shipmentFormValues(t, body, itemID)
		rec := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(token, true), false)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		assert.Equal(t, deliveryDetailPath(env.ProductID, env.MilestoneID, true), rec.Header().Get("Location"))
		assert.NotEmpty(t, rec.Header().Values("Set-Cookie"))
		require.Len(t, shipmentWrites(env), 1)
	})
}

func TestContainerShipmentRejectsInvalidWithoutWriting(t *testing.T) {
	itemID := uuid.New()
	otherItem := uuid.New()
	type mutation struct {
		name string
		do   func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder
	}
	cases := []mutation{
		{"missing confirmation", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Del("confirm")
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"wrong confirmation value", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Set("confirm", "yes")
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"extra field", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Set("entity_id", itemID.String())
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"duplicated intent", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form["workspace_intent"] = append(form["workspace_intent"], "second")
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"unexpected query", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return postWorkspaceForm(env.Mux, path+"?unexpected=1", form, true, env.Cookie)
		}},
		{"wrong origin", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return shipmentRawPost(env, path, form, func(r *http.Request) { r.Header.Set("Origin", workspaceTestOrigin+":8080") })
		}},
		{"wrong scheme", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return shipmentRawPost(env, path, form, func(r *http.Request) { r.Header.Set("Origin", "https://krill-ui.test") })
		}},
		{"conflicting referer", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return shipmentRawPost(env, path, form, func(r *http.Request) { r.Header.Set("Referer", "http://another.test/") })
		}},
		{"missing origin evidence", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return shipmentRawPost(env, path, form, func(r *http.Request) { r.Header.Del("Origin") })
		}},
		{"role loss before submit", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			env.App.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"other product", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return postWorkspaceForm(env.Mux, containerShipmentPath(uuid.New(), env.MilestoneID, itemID), form, true, env.Cookie)
		}},
		{"other container target", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return shipmentPost(env, env.PebbleID, itemID, form, true)
		}},
		{"mismatched item target", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return shipmentPost(env, env.MilestoneID, otherItem, form, true)
		}},
		{"missing token", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Del("workspace_intent")
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"forged token", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Set("workspace_intent", uuid.NewString())
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"token minted for another item", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
			otherToken, _ := shipmentFormValues(t, body, otherItem)
			require.NotEmpty(t, otherToken)
			return shipmentPost(env, env.MilestoneID, itemID, shipmentForm(otherToken, true), true)
		}},
		{"ineligible status after render", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			env.setStatus(env.MilestoneID, store.MilestoneStatusShipped)
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"already shipped after render", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			env.setBreakdown(env.MilestoneID, shipmentDoc(shipmentTestFeature(itemID, 7, "Delivery card")), slice.Document{})
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
		{"association removed after render", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			env.setBreakdown(env.MilestoneID, slice.Document{}, slice.Document{})
			return shipmentPost(env, env.MilestoneID, itemID, form, true)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newShipmentWriteEnv(t)
			env.setStatus(env.MilestoneID, store.MilestoneStatusInProgress)
			env.setBreakdown(env.MilestoneID, slice.Document{}, shipmentDoc(
				shipmentTestFeature(itemID, 7, "Delivery card"),
				shipmentTestFeature(otherItem, 8, "Other card")))
			body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
			token, _ := shipmentFormValues(t, body, itemID)
			require.NotEmpty(t, token)
			form := shipmentForm(token, true)
			path := containerShipmentPath(env.ProductID, env.MilestoneID, itemID)
			rec := tc.do(t, env, form, path)
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Zero(t, len(shipmentWrites(env)), "rejected submission sends no write")
			assert.NotContains(t, rec.Body.String(), "Marked C7 -- Delivery card shipped")
			if tc.name != "ineligible status after render" {
				assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.MilestoneID))
			}
		})
	}
}

func TestContainerShipmentRefusalIsInlineAndRetainsFreshConfirmation(t *testing.T) {
	itemID := uuid.New()
	env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
	body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
	token, _ := shipmentFormValues(t, body, itemID)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if _, ok := pathContainerAction(req.Path, "shipped"); ok {
			return http.StatusConflict, `{"error":"entity is not delivered by this container"}`
		}
		return env.respondAPI(req)
	})
	rec := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(token, true), true)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "Krill did not accept this shipment")
	assert.Contains(t, out, "No shipment was sent.")
	assert.Contains(t, out, `data-krill="item-shipment-error"`)
	fresh := shipmentFormHTML(t, out, itemID)
	assert.Contains(t, fresh, `name="confirm" value="1" required`)
	assert.NotContains(t, out, "Marked C7 -- Delivery card shipped")
	require.Len(t, shipmentWrites(env), 1)
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.MilestoneID))
	assert.Empty(t, env.breakdownOf(env.MilestoneID).shipped.Features)
}

func TestContainerShipmentPendingRepeatAndStaleReplayDoNotWriteAgain(t *testing.T) {
	itemID := uuid.New()
	env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
	body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
	token, _ := shipmentFormValues(t, body, itemID)
	form := shipmentForm(token, true)

	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if _, ok := pathContainerAction(req.Path, "shipped"); ok {
			select {
			case <-entered:
			default:
				close(entered)
			}
			<-release
			return env.respondAPI(req)
		}
		return env.respondAPI(req)
	})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- shipmentPost(env, env.MilestoneID, itemID, form, true) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("shipment write did not start")
	}

	repeat := shipmentPost(env, env.MilestoneID, itemID, form, true)
	require.Equal(t, http.StatusOK, repeat.Code)
	assert.Contains(t, repeat.Body.String(), "A shipment is still being sent")
	assert.NotContains(t, repeat.Body.String(), "Marked C7 -- Delivery card shipped")
	assert.Len(t, shipmentWrites(env), 1, "the pending repeat sends no second write")

	close(release)
	first := <-done
	require.Equal(t, http.StatusOK, first.Code)
	assert.Contains(t, first.Body.String(), "Marked C7 -- Delivery card shipped")
	assert.Len(t, shipmentWrites(env), 1)

	old := shipmentPost(env, env.MilestoneID, itemID, form, true)
	require.Equal(t, http.StatusOK, old.Code)
	assert.Contains(t, old.Body.String(), "This form is out of date")
	assert.NotContains(t, old.Body.String(), "Marked C7 -- Delivery card shipped")
	assert.Len(t, shipmentWrites(env), 1, "the consumed form cannot repeat the write")
}

func TestContainerShipmentUnknownThenExplicitCheckShowsShipped(t *testing.T) {
	itemID := uuid.New()
	env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
	body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
	token, _ := shipmentFormValues(t, body, itemID)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if id, ok := pathContainerAction(req.Path, "shipped"); ok {
			var decoded struct {
				EntityID string `json:"entity_id"`
			}
			require.NoError(t, json.Unmarshal(req.Body, &decoded))
			entityID, err := uuid.Parse(decoded.EntityID)
			require.NoError(t, err)
			require.True(t, env.applyShipmentWrite(id, entityID))
			return http.StatusBadGateway, `{}`
		}
		return env.respondAPI(req)
	})
	rec := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(token, true), true)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "did not confirm whether this shipment was recorded")
	assert.Contains(t, out, "C7 -- Delivery card")
	assert.Contains(t, out, "M6 UI facelift")
	assert.Contains(t, out, `data-krill="item-shipment-check"`)
	assert.Contains(t, out, "check=shipment")
	assert.Contains(t, out, "item="+itemID.String())
	assert.NotContains(t, out, `data-krill="item-shipment-form"`)
	assert.NotContains(t, out, "Marked C7 -- Delivery card shipped")
	assert.Len(t, shipmentWrites(env), 1)

	checkHref := containerShipmentCheckHref(env.ProductID, env.MilestoneID, itemID)
	check := deliveryWriteGet(env.Mux, checkHref, true, env.Cookie)
	require.Equal(t, http.StatusOK, check.Code)
	checked := check.Body.String()
	assert.Contains(t, checked, `data-krill="item-shipment-check-result"`)
	assert.Contains(t, checked, `data-krill-check-state="shipped"`)
	assert.Contains(t, checked, "C7 -- Delivery card is recorded as shipped on M6 UI facelift.")
	assert.Contains(t, checked, "shipped")
	assert.NotContains(t, checked, `data-krill="item-shipment-form"`)
	assert.Len(t, shipmentWrites(env), 1, "the check never writes")
}

func TestContainerShipmentUnreadableOrMissingCheckBlocksRetryUntilFresh(t *testing.T) {
	t.Run("unreadable check then fresh unshipped retry", func(t *testing.T) {
		itemID := uuid.New()
		env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
		body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
		token, _ := shipmentFormValues(t, body, itemID)
		env.API.onRequest(func(req recordedRequest) (int, string) {
			if _, ok := pathContainerAction(req.Path, "shipped"); ok {
				return http.StatusBadGateway, `{}`
			}
			return env.respondAPI(req)
		})
		rec := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(token, true), true)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "did not confirm whether this shipment was recorded")
		assert.Len(t, shipmentWrites(env), 1)

		env.setBreakdownErr(env.MilestoneID, errDeliveryReadFailed)
		checkHref := containerShipmentCheckHref(env.ProductID, env.MilestoneID, itemID)
		failed := deliveryWriteGet(env.Mux, checkHref, true, env.Cookie)
		require.Equal(t, http.StatusOK, failed.Code)
		failedBody := failed.Body.String()
		assert.Contains(t, failedBody, `data-krill-check-state="unverifiable"`)
		assert.Contains(t, failedBody, "could not be verified")
		assert.Contains(t, failedBody, `data-krill="item-shipment-check"`)
		assert.NotContains(t, failedBody, `data-krill="item-shipment-form"`)
		assert.Len(t, shipmentWrites(env), 1)

		ordinary := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
		assert.Contains(t, ordinary, "did not confirm whether this shipment was recorded")
		assert.NotContains(t, ordinary, `data-krill="item-shipment-form"`)
		assert.Len(t, shipmentWrites(env), 1)

		env.setBreakdownErr(env.MilestoneID, nil)
		checked := deliveryWriteGet(env.Mux, checkHref, true, env.Cookie)
		require.Equal(t, http.StatusOK, checked.Code)
		checkedBody := checked.Body.String()
		assert.Contains(t, checkedBody, `data-krill-check-state="unshipped"`)
		assert.Contains(t, checkedBody, "C7 -- Delivery card has no shipment record on M6 UI facelift.")
		freshToken, _ := shipmentFormValues(t, checkedBody, itemID)
		require.NotEmpty(t, freshToken)
		assert.NotEqual(t, token, freshToken, "a fresh check issues a new confirmation token")
		assert.NotContains(t, shipmentFormHTML(t, checkedBody, itemID), " checked")
		env.API.onRequest(env.respondAPI)

		retry := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(freshToken, true), true)
		require.Equal(t, http.StatusOK, retry.Code)
		assert.Contains(t, retry.Body.String(), "Marked C7 -- Delivery card shipped")
		assert.Len(t, shipmentWrites(env), 2)
	})

	t.Run("missing association cannot enable retry until checked again", func(t *testing.T) {
		itemID := uuid.New()
		env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
		body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
		token, _ := shipmentFormValues(t, body, itemID)
		env.API.onRequest(func(req recordedRequest) (int, string) {
			if _, ok := pathContainerAction(req.Path, "shipped"); ok {
				return http.StatusBadGateway, `{}`
			}
			return env.respondAPI(req)
		})
		rec := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(token, true), true)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "did not confirm")

		env.setBreakdown(env.MilestoneID, slice.Document{}, slice.Document{})
		checkHref := containerShipmentCheckHref(env.ProductID, env.MilestoneID, itemID)
		check := deliveryWriteGet(env.Mux, checkHref, true, env.Cookie)
		require.Equal(t, http.StatusOK, check.Code)
		checkBody := check.Body.String()
		assert.Contains(t, checkBody, `data-krill-check-state="unverifiable"`)
		assert.Contains(t, checkBody, "not associated with this container")
		assert.NotContains(t, checkBody, `data-krill="item-shipment-form"`)
		assert.Len(t, shipmentWrites(env), 1)

		env.setBreakdown(env.MilestoneID, slice.Document{}, shipmentDoc(shipmentTestFeature(itemID, 7, "Delivery card")))
		ordinary := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
		assert.NotContains(t, ordinary, `data-krill="item-shipment-form"`)
		assert.Contains(t, ordinary, "did not confirm whether this shipment was recorded")
		assert.Len(t, shipmentWrites(env), 1)

		ok := deliveryWriteGet(env.Mux, checkHref, true, env.Cookie)
		require.Equal(t, http.StatusOK, ok.Code)
		okBody := ok.Body.String()
		assert.Contains(t, okBody, `data-krill-check-state="unshipped"`)
		freshToken, _ := shipmentFormValues(t, okBody, itemID)
		assert.NotEmpty(t, freshToken)
	})
}

func TestContainerShipmentCommittedButRefreshFailedIsDistinguished(t *testing.T) {
	cases := []struct {
		name   string
		breakR func(env *deliveryWriteEnv)
		clearR func(env *deliveryWriteEnv)
	}{
		{"listing read", func(e *deliveryWriteEnv) { e.setListingErr(errDeliveryReadFailed) }, func(e *deliveryWriteEnv) { e.setListingErr(nil) }},
		{"breakdown read", func(e *deliveryWriteEnv) { e.setBreakdownErr(e.MilestoneID, errDeliveryReadFailed) }, func(e *deliveryWriteEnv) { e.setBreakdownErr(e.MilestoneID, nil) }},
		{"history read", func(e *deliveryWriteEnv) { e.setHistoryErr(errDeliveryReadFailed) }, func(e *deliveryWriteEnv) { e.setHistoryErr(nil) }},
		{"task read", func(e *deliveryWriteEnv) { e.setTasksErr(errDeliveryReadFailed) }, func(e *deliveryWriteEnv) { e.setTasksErr(nil) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			itemID := uuid.New()
			env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
			body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
			token, _ := shipmentFormValues(t, body, itemID)
			env.API.onRequest(func(req recordedRequest) (int, string) {
				if _, ok := pathContainerAction(req.Path, "shipped"); ok {
					status, payload := env.respondAPI(req)
					tc.breakR(env)
					return status, payload
				}
				return env.respondAPI(req)
			})
			rec := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(token, true), true)
			require.Equal(t, http.StatusOK, rec.Code)
			out := rec.Body.String()
			assert.Contains(t, out, "was recorded, but this container could not be fully refreshed")
			assert.Contains(t, out, `data-krill="item-shipment-check"`)
			assert.Contains(t, out, "check=shipment")
			assert.NotContains(t, out, "Marked C7 -- Delivery card shipped")
			assert.Len(t, shipmentWrites(env), 1)

			tc.clearR(env)
			check := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, env.MilestoneID, itemID), true, env.Cookie)
			require.Equal(t, http.StatusOK, check.Code)
			checked := check.Body.String()
			assert.Contains(t, checked, `data-krill-check-state="shipped"`)
			assert.Contains(t, checked, "C7 -- Delivery card is recorded as shipped on M6 UI facelift.")
			assert.NotContains(t, checked, `data-krill="item-shipment-form"`)
			assert.Len(t, shipmentWrites(env), 1)
		})
	}
}

func TestContainerShipmentSharedItemChangesOnlySelectedContainer(t *testing.T) {
	sharedItem := uuid.New()
	env := newShipmentWriteEnv(t)
	env.setStatus(env.ParentID, store.MilestoneStatusInProgress)
	env.setStatus(env.PebbleID, store.MilestoneStatusPartiallyComplete)
	parentDoc := shipmentDoc(shipmentTestFeature(sharedItem, 7, "Shared delivery card"))
	childDoc := shipmentDoc(shipmentTestFeature(sharedItem, 7, "Shared delivery card"))
	env.setBreakdown(env.ParentID, slice.Document{}, parentDoc)
	env.setBreakdown(env.PebbleID, slice.Document{}, childDoc)

	childBody := shipmentDetailBody(t, env, env.PebbleID, "?tab=delivery", true)
	childForm := shipmentFormHTML(t, childBody, sharedItem)
	assert.Contains(t, childForm, "P1 Workspace shell")
	token, _ := shipmentFormValues(t, childBody, sharedItem)
	rec := shipmentPost(env, env.PebbleID, sharedItem, shipmentForm(token, true), true)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Marked C7 -- Shared delivery card shipped on P1 Workspace shell.")

	writes := shipmentWrites(env)
	require.Len(t, writes, 1)
	assert.Equal(t, "/milestones/"+env.PebbleID.String()+"/shipped", writes[0].Path)
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.ParentID))
	assert.Equal(t, store.MilestoneStatusPartiallyComplete, env.statusOf(env.PebbleID))

	childPair := env.breakdownOf(env.PebbleID)
	require.Len(t, childPair.shipped.Features, 1)
	assert.Equal(t, sharedItem, childPair.shipped.Features[0].ID)
	parentPair := env.breakdownOf(env.ParentID)
	assert.Empty(t, parentPair.shipped.Features)
	require.Len(t, parentPair.unshipped.Features, 1, "the parent association is untouched")
	assert.Equal(t, sharedItem, parentPair.unshipped.Features[0].ID)

	parentBody := shipmentDetailBody(t, env, env.ParentID, "?tab=delivery", true)
	parentForm := shipmentFormHTML(t, parentBody, sharedItem)
	assert.Contains(t, parentForm, "M7 Console reads")
	assert.Contains(t, parentBody, "Unshipped")

	parentCheck := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, env.ParentID, sharedItem), true, env.Cookie)
	require.Equal(t, http.StatusOK, parentCheck.Code)
	assert.Contains(t, parentCheck.Body.String(), `data-krill-check-state="unshipped"`)
	assert.Contains(t, parentCheck.Body.String(), "has no shipment record on M7 Console reads.")

	childCheck := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, env.PebbleID, sharedItem), true, env.Cookie)
	require.Equal(t, http.StatusOK, childCheck.Code)
	assert.Contains(t, childCheck.Body.String(), `data-krill-check-state="shipped"`)
	assert.Contains(t, childCheck.Body.String(), "is recorded as shipped on P1 Workspace shell.")
}

func TestContainerShipmentCheckUnverifiableWhenContainerUnreadableOrMissing(t *testing.T) {
	t.Run("listing read fails", func(t *testing.T) {
		itemID := uuid.New()
		env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
		env.setListingErr(errDeliveryReadFailed)
		rec := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, env.MilestoneID, itemID), true, env.Cookie)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, `data-krill-check-state="unverifiable"`)
		assert.Contains(t, body, "could not be verified")
		assert.NotContains(t, body, `data-krill="item-shipment-form"`)
		assert.Empty(t, shipmentWrites(env))
	})

	t.Run("container missing", func(t *testing.T) {
		itemID := uuid.New()
		env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
		missingContainer := uuid.New()
		rec := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, missingContainer, itemID), true, env.Cookie)
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, `data-krill-check-state="unverifiable"`)
		assert.Contains(t, body, "could not be verified")
		assert.NotContains(t, body, `data-krill="item-shipment-form"`)
		assert.Empty(t, shipmentWrites(env))
	})
}

func TestContainerShipmentSharedItemInverseStatesStayIsolated(t *testing.T) {
	sharedItem := uuid.New()
	env := newShipmentWriteEnv(t)
	env.setStatus(env.ParentID, store.MilestoneStatusInProgress)
	env.setStatus(env.PebbleID, store.MilestoneStatusPartiallyComplete)
	sharedDoc := shipmentDoc(shipmentTestFeature(sharedItem, 7, "Shared delivery card"))
	env.setBreakdown(env.ParentID, slice.Document{}, sharedDoc)
	env.setBreakdown(env.PebbleID, slice.Document{}, sharedDoc)

	parentBody := shipmentDetailBody(t, env, env.ParentID, "?tab=delivery", true)
	parentToken, _ := shipmentFormValues(t, parentBody, sharedItem)
	require.NotEmpty(t, parentToken)
	childBody := shipmentDetailBody(t, env, env.PebbleID, "?tab=delivery", true)
	childToken, _ := shipmentFormValues(t, childBody, sharedItem)
	require.NotEmpty(t, childToken)
	assert.NotEqual(t, parentToken, childToken, "each container's association has its own confirmation")

	// Another writer ships the shared item on the parent only.
	env.setBreakdown(env.ParentID, sharedDoc, slice.Document{})

	parentRec := shipmentPost(env, env.ParentID, sharedItem, shipmentForm(parentToken, true), true)
	require.Equal(t, http.StatusOK, parentRec.Code)
	assert.Contains(t, parentRec.Body.String(), "already has a shipment record on this container")
	assert.Zero(t, len(shipmentWrites(env)), "an already-shipped parent association sends no write")

	parentAfter := shipmentDetailBody(t, env, env.ParentID, "?tab=delivery", true)
	assert.NotContains(t, parentAfter, `id="shipment-form-`+sharedItem.String()+`"`)
	childAfter := shipmentDetailBody(t, env, env.PebbleID, "?tab=delivery", true)
	assert.Contains(t, shipmentFormHTML(t, childAfter, sharedItem), "P1 Workspace shell")

	parentCheck := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, env.ParentID, sharedItem), true, env.Cookie)
	require.Equal(t, http.StatusOK, parentCheck.Code)
	assert.Contains(t, parentCheck.Body.String(), `data-krill-check-state="shipped"`)
	assert.Contains(t, parentCheck.Body.String(), "is recorded as shipped on M7 Console reads.")
	childCheck := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, env.PebbleID, sharedItem), true, env.Cookie)
	require.Equal(t, http.StatusOK, childCheck.Code)
	assert.Contains(t, childCheck.Body.String(), `data-krill-check-state="unshipped"`)
	assert.Contains(t, childCheck.Body.String(), "has no shipment record on P1 Workspace shell.")

	childRec := shipmentPost(env, env.PebbleID, sharedItem, shipmentForm(childToken, true), true)
	require.Equal(t, http.StatusOK, childRec.Code)
	assert.Contains(t, childRec.Body.String(), "Marked C7 -- Shared delivery card shipped on P1 Workspace shell.")

	writes := shipmentWrites(env)
	require.Len(t, writes, 1)
	assert.Equal(t, "/milestones/"+env.PebbleID.String()+"/shipped", writes[0].Path)
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.ParentID))
	assert.Equal(t, store.MilestoneStatusPartiallyComplete, env.statusOf(env.PebbleID))

	parentPair := env.breakdownOf(env.ParentID)
	require.Len(t, parentPair.shipped.Features, 1, "the parent's shipped association is unchanged")
	assert.Equal(t, sharedItem, parentPair.shipped.Features[0].ID)
	assert.Empty(t, parentPair.unshipped.Features)
	childPair := env.breakdownOf(env.PebbleID)
	require.Len(t, childPair.shipped.Features, 1)
	assert.Equal(t, sharedItem, childPair.shipped.Features[0].ID)
	assert.Empty(t, childPair.unshipped.Features)

	childCheckAfter := deliveryWriteGet(env.Mux, containerShipmentCheckHref(env.ProductID, env.PebbleID, sharedItem), true, env.Cookie)
	require.Equal(t, http.StatusOK, childCheckAfter.Code)
	assert.Contains(t, childCheckAfter.Body.String(), `data-krill-check-state="shipped"`)
}

func TestContainerShipmentUnreadableScopeBeforeWriteSendsNothing(t *testing.T) {
	itemID := uuid.New()
	env := shipmentSetup(t, uuid.Nil, store.MilestoneStatusInProgress, itemID)
	body := shipmentDetailBody(t, env, env.MilestoneID, "?tab=delivery", true)
	token, _ := shipmentFormValues(t, body, itemID)
	require.NotEmpty(t, token)

	env.setBreakdownErr(env.MilestoneID, errDeliveryReadFailed)
	rec := shipmentPost(env, env.MilestoneID, itemID, shipmentForm(token, true), true)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "delivery scope could not be read, so no shipment was sent")
	assert.Contains(t, out, `data-krill="item-shipment-feedback"`)
	assert.Contains(t, out, `data-krill="item-shipment-check"`)
	assert.NotContains(t, out, "Marked C7 -- Delivery card shipped")
	assert.Empty(t, shipmentWrites(env), "an unreadable scope sends no write")
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.MilestoneID))

	env.setBreakdownErr(env.MilestoneID, nil)
	checkHref := containerShipmentCheckHref(env.ProductID, env.MilestoneID, itemID)
	check := deliveryWriteGet(env.Mux, checkHref, true, env.Cookie)
	require.Equal(t, http.StatusOK, check.Code)
	checked := check.Body.String()
	assert.Contains(t, checked, `data-krill-check-state="unshipped"`)
	freshToken, _ := shipmentFormValues(t, checked, itemID)
	require.NotEmpty(t, freshToken)
	assert.NotEqual(t, token, freshToken)
	assert.Empty(t, shipmentWrites(env))
}
