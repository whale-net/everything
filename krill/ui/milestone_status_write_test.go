package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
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

var (
	statusIntentPattern = regexp.MustCompile(`name="workspace_intent" value="([^"]+)"`)
	statusActionPattern = regexp.MustCompile(`name="action" value="([^"]*)"`)
)

func statusFormValues(t *testing.T, body string) (token, action string) {
	t.Helper()
	if m := statusIntentPattern.FindStringSubmatch(body); len(m) == 2 {
		token = m[1]
	}
	if m := statusActionPattern.FindStringSubmatch(body); len(m) == 2 {
		action = m[1]
	}
	return token, action
}

func statusReportBody(t *testing.T, env *deliveryWriteEnv, containerID uuid.UUID, query string, hx bool) string {
	t.Helper()
	rec := deliveryWriteGet(env.Mux, env.pagePath(containerID)+query, hx, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return rec.Body.String()
}

func statusSeedHistory(env *deliveryWriteEnv, containerID uuid.UUID, status store.MilestoneStatus) {
	env.setHistory(containerID, []store.MilestoneStatusEvent{{
		ID:                  uuid.New(),
		MilestoneID:         containerID,
		Status:              status,
		CreatedAt:           time.Now().UTC(),
		CreatedByActing:     store.Subject{Iss: env.Iss, Sub: env.Sub, Kind: store.SubjectKindHuman},
		CreatedByOnBehalfOf: store.Subject{Iss: env.Iss, Sub: env.Sub, Kind: store.SubjectKindHuman},
	}})
}

func statusForm(token, action, tab, note string, ack bool) url.Values {
	form := url.Values{
		"workspace_intent": {token},
		"action":           {action},
		"tab":              {tab},
		"note":             {note},
	}
	if ack {
		form.Set("acknowledge", "1")
	}
	return form
}

func statusWriteCount(env *deliveryWriteEnv) int {
	return len(deliveryWriteWrites(env.API))
}

func statusDecodeWrite(t *testing.T, env *deliveryWriteEnv) (recordedRequest, map[string]any) {
	t.Helper()
	writes := deliveryWriteWrites(env.API)
	require.Len(t, writes, 1)
	var body map[string]any
	require.NoError(t, json.Unmarshal(writes[0].Body, &body))
	return writes[0], body
}

func TestContainerStatusFormNamesContainerAndOnlyEligibleEdge(t *testing.T) {
	edges := []struct {
		name        string
		from        store.MilestoneStatus
		key         string
		label       string
		to          store.MilestoneStatus
		requiresAck bool
		partialNote bool
	}{
		{"start", store.MilestoneStatusPlanned, "start", "Start work", store.MilestoneStatusInProgress, true, false},
		{"partial", store.MilestoneStatusInProgress, "partial", "Report partially complete", store.MilestoneStatusPartiallyComplete, false, true},
		{"resume", store.MilestoneStatusPartiallyComplete, "resume", "Resume work", store.MilestoneStatusInProgress, false, false},
	}
	for _, kind := range []struct {
		name string
		id   func(*deliveryWriteEnv) uuid.UUID
		tag  string
	}{
		{"milestone", func(e *deliveryWriteEnv) uuid.UUID { return e.MilestoneID }, "M6 UI facelift"},
		{"milepebble", func(e *deliveryWriteEnv) uuid.UUID { return e.PebbleID }, "P1 Workspace shell"},
	} {
		for _, edge := range edges {
			t.Run(kind.name+"/"+edge.name, func(t *testing.T) {
				env := newDeliveryWriteEnv(t)
				id := kind.id(env)
				env.setStatus(id, edge.from)
				body := statusReportBody(t, env, id, "", true)

				require.Contains(t, body, `data-krill="container-report"`)
				assert.Contains(t, body, kind.tag, "the report names the container")
				assert.Contains(t, body, "Tasks, assignments and claims do not change.")
				assert.Contains(t, body, edge.label)
				if edge.requiresAck {
					assert.Contains(t, body, `name="acknowledge"`)
					assert.Contains(t, body, "Starting work cannot be undone here.")
				} else {
					assert.NotContains(t, body, `name="acknowledge"`)
				}
				if edge.partialNote {
					assert.Contains(t, body, "work has stopped")
					assert.Contains(t, body, "Overview")
					assert.Contains(t, body, "in-flight list")
				}
				token, action := statusFormValues(t, body)
				assert.NotEmpty(t, token)
				assert.Equal(t, edge.key, action)
				assert.Equal(t, string(edge.to), env.currentActionTarget(t, body))
			})
		}
	}
}

// currentActionTarget is a small guard that the GET page's status badge is
// the container's status; helper attached to env for readability.
func (e *deliveryWriteEnv) currentActionTarget(t *testing.T, body string) string {
	t.Helper()
	for _, a := range containerStatusActions {
		if strings.Contains(body, `value="`+a.key+`"`) {
			return string(a.to)
		}
	}
	return ""
}

func TestContainerStatusIneligibleStatusHasNoReportControls(t *testing.T) {
	for _, status := range []store.MilestoneStatus{
		store.MilestoneStatusNotStarted,
		store.MilestoneStatusInDesign,
		store.MilestoneStatusDesigned,
		store.MilestoneStatusShipped,
		store.MilestoneStatusAbandoned,
	} {
		t.Run(string(status), func(t *testing.T) {
			env := newDeliveryWriteEnv(t)
			env.setStatus(env.MilestoneID, status)
			body := statusReportBody(t, env, env.MilestoneID, "", true)
			assert.NotContains(t, body, `data-krill="container-report"`)
			assert.NotContains(t, body, `data-krill="container-report-form"`)
		})
	}
}

func TestContainerStatusHappyPathsBothKindsAndEdges(t *testing.T) {
	edges := []struct {
		key  string
		from store.MilestoneStatus
		to   store.MilestoneStatus
		ack  bool
		next string
	}{
		{"start", store.MilestoneStatusPlanned, store.MilestoneStatusInProgress, true, "partial"},
		{"partial", store.MilestoneStatusInProgress, store.MilestoneStatusPartiallyComplete, false, "resume"},
		{"resume", store.MilestoneStatusPartiallyComplete, store.MilestoneStatusInProgress, false, "partial"},
	}
	for _, kind := range []struct {
		name  string
		id    func(*deliveryWriteEnv) uuid.UUID
		other func(*deliveryWriteEnv) uuid.UUID
	}{
		{"milestone", func(e *deliveryWriteEnv) uuid.UUID { return e.MilestoneID }, func(e *deliveryWriteEnv) uuid.UUID { return e.PebbleID }},
		{"milepebble", func(e *deliveryWriteEnv) uuid.UUID { return e.PebbleID }, func(e *deliveryWriteEnv) uuid.UUID { return e.MilestoneID }},
	} {
		for _, edge := range edges {
			t.Run(kind.name+"/"+edge.key, func(t *testing.T) {
				env := newDeliveryWriteEnv(t)
				id := kind.id(env)
				other := kind.other(env)
				env.setStatus(id, edge.from)
				env.setStatus(other, store.MilestoneStatusShipped)
				statusSeedHistory(env, id, edge.from)
				const note = "Reported from the detail rail."
				body := statusReportBody(t, env, id, "", true)
				token, action := statusFormValues(t, body)
				require.NotEmpty(t, token)
				require.Equal(t, edge.key, action)

				rec := postWorkspaceForm(env.Mux, env.statusPath(id), statusForm(token, action, "overview", note, edge.ack), true, env.Cookie)
				require.Equal(t, http.StatusOK, rec.Code)
				page := rec.Body.String()
				assert.Contains(t, page, `id="`+pages.MilestoneDetailAnchor+`"`)
				assert.NotContains(t, page, "<html")
				assert.Contains(t, page, containerStatusSuccessToast(edge.key, env.nameOf(id)))
				assert.Contains(t, page, `data-krill-change-count="2"`, "history count agrees with the fresh read")

				write, decoded := statusDecodeWrite(t, env)
				assert.Equal(t, http.MethodPost, write.Method)
				assert.Equal(t, "/milestones/"+id.String()+"/status", write.Path)
				assert.Equal(t, string(edge.to), decoded["status"])
				assert.Equal(t, note, decoded["note"])
				require.Len(t, decoded, 2, "status and optional note are the only fields sent")

				assert.Equal(t, edge.to, env.statusOf(id))
				assert.Equal(t, store.MilestoneStatusShipped, env.statusOf(other), "the other container is untouched")
				events := env.historyOf(id)
				require.Len(t, events, 2)
				require.NotNil(t, events[1].Note)
				assert.Equal(t, note, *events[1].Note)
				assert.Equal(t, env.Sub, events[1].CreatedByActing.Sub)
				assert.Equal(t, env.Sub, events[1].CreatedByOnBehalfOf.Sub)

				freshToken, nextAction := statusFormValues(t, page)
				assert.NotEmpty(t, freshToken, "a fresh action for the new status is offered")
				assert.Equal(t, edge.next, nextAction)
			})
		}
	}
}

func (e *deliveryWriteEnv) nameOf(id uuid.UUID) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.containerNameLocked(id)
}

func TestContainerStatusNoteIsAttributedInHistoryAndOptionalWhenEmpty(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	require.NotEmpty(t, token)

	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "Kickoff note for history", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)

	historyPage := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"/status-history", false, env.Cookie)
	require.Equal(t, http.StatusOK, historyPage.Code)
	history := historyPage.Body.String()
	assert.Contains(t, history, "Kickoff note for history")
	assert.Contains(t, history, env.Sub)

	// Empty note: the next edge sends status only.
	body = rec.Body.String()
	nextToken, nextAction := statusFormValues(t, body)
	require.NotEmpty(t, nextToken)
	rec = postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(nextToken, nextAction, "overview", "  ", false), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)

	writes := deliveryWriteWrites(env.API)
	require.Len(t, writes, 2)
	var second map[string]any
	require.NoError(t, json.Unmarshal(writes[1].Body, &second))
	assert.Equal(t, map[string]any{"status": string(store.MilestoneStatusPartiallyComplete)}, second)
	assertOperatorAttribution(t, env.API, env.Sub)
}

func TestContainerStatusStartRequiresAcknowledgementAndKeepsNote(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	require.Equal(t, "start", action)

	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "keep this note", false), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "Acknowledge that starting work cannot be undone here")
	assert.Contains(t, out, "No status change was sent.")
	assert.Contains(t, out, "keep this note")
	assert.Zero(t, statusWriteCount(env), "missing acknowledgement sends no write")
	assert.Equal(t, store.MilestoneStatusPlanned, env.statusOf(env.MilestoneID))
	assert.Empty(t, env.historyOf(env.MilestoneID))
}

func TestContainerStatusForbiddenAlternativesAndForgedActionsWriteNothing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status store.MilestoneStatus
		action string
	}{
		{"planned to partial", store.MilestoneStatusPlanned, "partial"},
		{"planned to resume", store.MilestoneStatusPlanned, "resume"},
		{"in progress to start", store.MilestoneStatusInProgress, "start"},
		{"partially complete to partial", store.MilestoneStatusPartiallyComplete, "partial"},
		{"designed to start", store.MilestoneStatusDesigned, "start"},
		{"unknown action", store.MilestoneStatusPlanned, "ship"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newDeliveryWriteEnv(t)
			env.setStatus(env.MilestoneID, tc.status)
			// Mint a real token for the container so the refusal is the
			// edge check, not an absent token.
			env.setStatus(env.MilestoneID, store.MilestoneStatusPlanned)
			body := statusReportBody(t, env, env.MilestoneID, "", true)
			token, _ := statusFormValues(t, body)
			require.NotEmpty(t, token)
			env.setStatus(env.MilestoneID, tc.status)

			rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
				statusForm(token, tc.action, "overview", "note", tc.action == "start"), true, env.Cookie)
			require.Equal(t, http.StatusOK, rec.Code)
			out := rec.Body.String()
			assert.NotContains(t, out, "Started work on")
			assert.NotContains(t, out, "Reported M6 UI facelift partially complete")
			assert.Zero(t, statusWriteCount(env), "an ineligible edge sends no write")
		})
	}
}

func TestContainerStatusRejectsForgedFieldsOriginsTargetsAndRoleLoss(t *testing.T) {
	type mutation struct {
		name string
		do   func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder
	}
	rawPost := func(env *deliveryWriteEnv, path string, form url.Values, mutate func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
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
	cases := []mutation{
		{"extra actor field", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Set("actor", "forged")
			return postWorkspaceForm(env.Mux, path, form, true, env.Cookie)
		}},
		{"extra status field", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Set("status", "shipped")
			return postWorkspaceForm(env.Mux, path, form, true, env.Cookie)
		}},
		{"duplicated intent field", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form["workspace_intent"] = append(form["workspace_intent"], "second")
			return postWorkspaceForm(env.Mux, path, form, true, env.Cookie)
		}},
		{"unexpected query", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return postWorkspaceForm(env.Mux, path+"?unexpected=1", form, true, env.Cookie)
		}},
		{"wrong origin", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return rawPost(env, path, form, func(r *http.Request) { r.Header.Set("Origin", workspaceTestOrigin+":8080") })
		}},
		{"wrong scheme", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return rawPost(env, path, form, func(r *http.Request) { r.Header.Set("Origin", "https://krill-ui.test") })
		}},
		{"conflicting referer", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return rawPost(env, path, form, func(r *http.Request) { r.Header.Set("Referer", "http://another.test/") })
		}},
		{"missing origin evidence", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return rawPost(env, path, form, func(r *http.Request) { r.Header.Del("Origin") })
		}},
		{"other product", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return postWorkspaceForm(env.Mux, containerStatusPath(uuid.New(), env.MilestoneID), form, true, env.Cookie)
		}},
		{"other container target", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			return postWorkspaceForm(env.Mux, env.statusPath(env.ParentID), form, true, env.Cookie)
		}},
		{"missing token", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Del("workspace_intent")
			return postWorkspaceForm(env.Mux, path, form, true, env.Cookie)
		}},
		{"invalid tab field", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			form.Set("tab", "elsewhere")
			return postWorkspaceForm(env.Mux, path, form, true, env.Cookie)
		}},
		{"role loss before submit", func(t *testing.T, env *deliveryWriteEnv, form url.Values, path string) *httptest.ResponseRecorder {
			env.App.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
			return postWorkspaceForm(env.Mux, path, form, true, env.Cookie)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newDeliveryWriteEnv(t)
			body := statusReportBody(t, env, env.MilestoneID, "", true)
			token, action := statusFormValues(t, body)
			require.NotEmpty(t, token)
			form := statusForm(token, action, "overview", "note", true)
			rec := tc.do(t, env, form, env.statusPath(env.MilestoneID))
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Zero(t, statusWriteCount(env), "rejected submission sends no write")
			assert.NotContains(t, rec.Body.String(), "Started work on")
			assert.Equal(t, store.MilestoneStatusPlanned, env.statusOf(env.MilestoneID))
		})
	}
}

func TestContainerStatusReaderSeesNoReportControls(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	env.App.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
	rec := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID), false, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.NotContains(t, body, `data-krill="container-report"`)
	assert.NotContains(t, body, `data-krill="container-report-form"`)
	assert.NotContains(t, body, "Report status")
}

func TestContainerStatusPendingFormDoesNotRepeatAndOldFormIsStale(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	require.NotEmpty(t, token)
	form := statusForm(token, action, "overview", "pending note", true)

	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if id, ok := pathContainerAction(req.Path, "status"); ok {
			select {
			case <-entered:
			default:
				close(entered)
			}
			<-release
			var decoded struct {
				Status string  `json:"status"`
				Note   *string `json:"note"`
			}
			_ = json.Unmarshal(req.Body, &decoded)
			env.applyStatusTransition(id, store.MilestoneStatus(decoded.Status), decoded.Note)
			return http.StatusCreated, fmt.Sprintf(`{"id":%q}`, uuid.NewString())
		}
		return env.respondAPI(req)
	})

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID), form, true, env.Cookie)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture write did not start")
	}
	repeat := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID), form, true, env.Cookie)
	assert.Contains(t, repeat.Body.String(), "still being sent")
	assert.NotContains(t, repeat.Body.String(), "Started work on")
	assert.Equal(t, 1, statusWriteCount(env), "the pending repeat sends no second write")
	close(release)

	first := <-done
	require.Equal(t, http.StatusOK, first.Code)
	assert.Contains(t, first.Body.String(), "Started work on")
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.MilestoneID))

	old := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID), form, true, env.Cookie)
	require.Equal(t, http.StatusOK, old.Code)
	assert.Contains(t, old.Body.String(), "out of date")
	assert.Equal(t, 1, statusWriteCount(env), "the consumed form cannot repeat the write")
}

func TestContainerStatusKnownRefusalIsInlineAndKeepsNote(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if _, ok := pathContainerAction(req.Path, "status"); ok {
			return http.StatusConflict, `{"error":"milestone status: illegal transition"}`
		}
		return env.respondAPI(req)
	})
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "keep this refusal note", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "Krill refused this status report")
	assert.Contains(t, out, "No status change was sent.")
	assert.Contains(t, out, "keep this refusal note")
	assert.NotContains(t, out, "Started work on")
	assert.Equal(t, 1, statusWriteCount(env))
	assert.Equal(t, store.MilestoneStatusPlanned, env.statusOf(env.MilestoneID))
	assert.Empty(t, env.historyOf(env.MilestoneID))
}

func TestContainerStatusUnknownOutcomeThenExplicitCheckRecovers(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if id, ok := pathContainerAction(req.Path, "status"); ok {
			var decoded struct {
				Status string  `json:"status"`
				Note   *string `json:"note"`
			}
			_ = json.Unmarshal(req.Body, &decoded)
			env.applyStatusTransition(id, store.MilestoneStatus(decoded.Status), decoded.Note)
			return http.StatusBadGateway, `{}`
		}
		return env.respondAPI(req)
	})
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "maybe recorded", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "did not confirm whether the status change was recorded")
	assert.Contains(t, out, `data-krill="container-report-check"`)
	assert.Contains(t, out, "check=status")
	assert.NotContains(t, out, "Started work on")
	assert.NotContains(t, out, `data-krill="container-report-form"`)
	assert.Equal(t, 1, statusWriteCount(env))

	// An explicit check re-reads the target and re-offers the next edge; it
	// never replays the old form.
	check := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"?check=status", true, env.Cookie)
	require.Equal(t, http.StatusOK, check.Code)
	checked := check.Body.String()
	assert.Contains(t, checked, "Container checked")
	newToken, newAction := statusFormValues(t, checked)
	assert.NotEmpty(t, newToken)
	assert.Equal(t, "partial", newAction)
	assert.Equal(t, 1, statusWriteCount(env), "the check never writes")
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.MilestoneID))

	retry := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(newToken, newAction, "overview", "resumed from check", false), true, env.Cookie)
	require.Equal(t, http.StatusOK, retry.Code)
	assert.Equal(t, 2, statusWriteCount(env), "only the explicit retry writes again")
	assert.Equal(t, store.MilestoneStatusPartiallyComplete, env.statusOf(env.MilestoneID))
}

func TestContainerStatusCommittedButUnreadableDistinguishedAndChecked(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if id, ok := pathContainerAction(req.Path, "status"); ok {
			var decoded struct {
				Status string  `json:"status"`
				Note   *string `json:"note"`
			}
			_ = json.Unmarshal(req.Body, &decoded)
			env.applyStatusTransition(id, store.MilestoneStatus(decoded.Status), decoded.Note)
			env.setListingErr(errDeliveryReadFailed)
			return http.StatusCreated, fmt.Sprintf(`{"id":%q}`, uuid.NewString())
		}
		return env.respondAPI(req)
	})
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "recorded note", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "was recorded, but this container could not be fully refreshed")
	assert.Contains(t, out, `data-krill="container-report-check"`)
	assert.NotContains(t, out, "Started work on")
	assert.NotContains(t, out, `data-krill="container-report-form"`)
	assert.Equal(t, 1, statusWriteCount(env))

	env.setListingErr(nil)
	check := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"?check=status", true, env.Cookie)
	require.Equal(t, http.StatusOK, check.Code)
	checked := check.Body.String()
	assert.Contains(t, checked, "Container checked")
	assert.Contains(t, checked, `data-krill="container-report-form"`)
	_, checkedAction := statusFormValues(t, checked)
	assert.Equal(t, "partial", checkedAction)
	assert.Equal(t, 1, statusWriteCount(env), "the check never writes")
}

func TestContainerStatusFailedCheckKeepsRecoveryGateThenRecovers(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if _, ok := pathContainerAction(req.Path, "status"); ok {
			return http.StatusBadGateway, `{}`
		}
		return env.respondAPI(req)
	})
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "still planned", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "did not confirm")

	env.setHistoryErr(errDeliveryReadFailed)
	failedCheck := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"?check=status", true, env.Cookie)
	require.Equal(t, http.StatusOK, failedCheck.Code)
	failedBody := failedCheck.Body.String()
	assert.Contains(t, failedBody, "did not confirm whether the status change was recorded")
	assert.Contains(t, failedBody, `data-krill="container-report-check"`)
	assert.NotContains(t, failedBody, `data-krill="container-report-form"`)
	assert.Equal(t, 1, statusWriteCount(env))

	env.setHistoryErr(nil)
	// A failed listing read during a check keeps the same recovery gate.
	env.setListingErr(errDeliveryReadFailed)
	listingFailed := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"?check=status", true, env.Cookie)
	require.Equal(t, http.StatusOK, listingFailed.Code)
	listingBody := listingFailed.Body.String()
	assert.Contains(t, listingBody, "did not confirm whether the status change was recorded")
	assert.NotContains(t, listingBody, `data-krill="container-report-form"`)
	assert.Equal(t, 1, statusWriteCount(env))
	env.setListingErr(nil)

	okCheck := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"?check=status", true, env.Cookie)
	require.Equal(t, http.StatusOK, okCheck.Code)
	okBody := okCheck.Body.String()
	assert.Contains(t, okBody, "Container checked")
	checkedToken, checkedAction := statusFormValues(t, okBody)
	assert.NotEmpty(t, checkedToken)
	assert.Equal(t, "start", checkedAction)
	assert.Equal(t, 1, statusWriteCount(env))
}

func TestContainerStatusRefusalUnrefreshedKeepsDraftAcrossCheck(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if _, ok := pathContainerAction(req.Path, "status"); ok {
			env.setListingErr(errDeliveryReadFailed)
			return http.StatusConflict, `{"error":"milestone status: illegal transition"}`
		}
		return env.respondAPI(req)
	})
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "draft note to recover", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, "Krill refused this status report")
	assert.Contains(t, out, "No status change was recorded")
	assert.Contains(t, out, "draft note to recover")
	assert.Contains(t, out, `data-krill="container-report-check"`)
	assert.Equal(t, 1, statusWriteCount(env))

	env.setListingErr(nil)
	check := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"?check=status", true, env.Cookie)
	require.Equal(t, http.StatusOK, check.Code)
	checked := check.Body.String()
	assert.Contains(t, checked, "Container checked")
	checkedToken, checkedAction := statusFormValues(t, checked)
	assert.NotEmpty(t, checkedToken)
	assert.Equal(t, "start", checkedAction)
	assert.Contains(t, checked, "draft note to recover", "the check restores the unsent note")
	assert.Equal(t, 1, statusWriteCount(env))
}

func TestContainerStatusSelfTransitionIsDistinctAndRecordsNoNote(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, action := statusFormValues(t, body)
	// A concurrent writer moved it to in progress before this request landed:
	// the API accepts the self-transition with 200 and writes no event.
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if id, ok := pathContainerAction(req.Path, "status"); ok {
			env.setStatus(id, store.MilestoneStatusInProgress)
			return http.StatusOK, `{"id":""}`
		}
		return env.respondAPI(req)
	})
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, action, "overview", "note that must not be recorded", true), false, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code, "a self-transition renders inline rather than redirecting")
	out := rec.Body.String()
	assert.Contains(t, out, "<html")
	assert.Contains(t, out, "was already in progress")
	assert.Contains(t, out, "No new status change or note was recorded")
	assert.NotContains(t, out, "Started work on")
	assert.Empty(t, env.historyOf(env.MilestoneID), "a self-transition records no event or note")
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.MilestoneID))
	assert.Equal(t, 1, statusWriteCount(env))
}

func TestContainerStatusNoJSRedirectAndRefusalPreserveSelectedTab(t *testing.T) {
	t.Run("success redirects to delivery tab", func(t *testing.T) {
		env := newDeliveryWriteEnv(t)
		body := statusReportBody(t, env, env.MilestoneID, "?tab=delivery", false)
		token, action := statusFormValues(t, body)
		require.NotEmpty(t, token)
		rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
			statusForm(token, action, "delivery", "", true), false, env.Cookie)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		assert.Equal(t, env.pagePath(env.MilestoneID)+"?tab=delivery", rec.Header().Get("Location"))
		assert.NotEmpty(t, rec.Header().Values("Set-Cookie"), "the success flash rides the redirect")
		assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.MilestoneID))
	})
	t.Run("refusal stays in shell on delivery tab", func(t *testing.T) {
		env := newDeliveryWriteEnv(t)
		body := statusReportBody(t, env, env.MilestoneID, "?tab=delivery", false)
		token, action := statusFormValues(t, body)
		require.NotEmpty(t, token)
		rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
			statusForm(token, action, "delivery", "kept note", false), false, env.Cookie)
		require.Equal(t, http.StatusOK, rec.Code)
		out := rec.Body.String()
		assert.Contains(t, out, "<html")
		assert.Contains(t, out, `data-krill="milestone-delivery-card"`)
		assert.Contains(t, out, "Acknowledge that starting work cannot be undone here")
		assert.Contains(t, out, "kept note")
		assert.Zero(t, statusWriteCount(env))
	})
}

func TestContainerStatusRefreshShowsCountsWarningsAndAvailableActions(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	env.setBreakdown(env.MilestoneID, slice.Document{}, slice.Document{
		Features: []slice.FeatureEntity{{EntityRef: slice.EntityRef{ID: uuid.New()}, Name: "Outstanding feature", DisplayNumber: 1}},
	})
	body := statusReportBody(t, env, env.MilestoneID, "", true)
	token, _ := statusFormValues(t, body)
	// Move to in progress, then report partially complete so the rail and
	// Delivery warning update from the fresh read.
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(token, "start", "overview", "", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	nextToken, nextAction := statusFormValues(t, rec.Body.String())
	require.Equal(t, "partial", nextAction)

	rec = postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
		statusForm(nextToken, nextAction, "overview", "stopped for now", false), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	out := rec.Body.String()
	assert.Contains(t, out, string(store.MilestoneStatusPartiallyComplete))
	assert.Contains(t, out, `data-krill-change-count="2"`)
	nextToken, nextAction = statusFormValues(t, out)
	assert.NotEmpty(t, nextToken)
	assert.Equal(t, "resume", nextAction)
	assert.Contains(t, out, "Resume work")
}

func TestContainerStatusFormOffersLoadingStateAndNoTypedIdentifiers(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.PebbleID, "", true)
	assert.Contains(t, body, `class="badge`, "the container status renders as a badge")
	assert.Contains(t, body, `hx-indicator="#container-report-submit"`)
	assert.Contains(t, body, `hx-disable="#container-report-submit"`)
	assert.Contains(t, body, `hx-sync="this:drop"`)
	assert.Contains(t, body, `hx-target="#`+pages.MilestoneDetailAnchor+`"`)
	assert.Contains(t, body, `name="acknowledge" value="1" required`)
	for _, typed := range []string{
		`name="product_id"`, `name="container_id"`, `name="milestone_id"`, `name="milepebble_id"`,
	} {
		assert.NotContains(t, body, typed, "operators pick containers, they never type identifiers")
	}
	// The consequence notice precedes the submit control inside the form.
	consequence := strings.Index(body, `data-krill="container-report-consequence"`)
	submit := strings.Index(body, `data-krill="container-report-submit"`)
	require.Greater(t, consequence, 0)
	require.Greater(t, submit, consequence)
}

func TestContainerStatusMilepebbleUncertainOutcomeThenCheckRecovers(t *testing.T) {
	env := newDeliveryWriteEnv(t)
	body := statusReportBody(t, env, env.PebbleID, "", true)
	token, action := statusFormValues(t, body)
	require.Equal(t, "start", action)
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if id, ok := pathContainerAction(req.Path, "status"); ok {
			var decoded struct {
				Status string  `json:"status"`
				Note   *string `json:"note"`
			}
			_ = json.Unmarshal(req.Body, &decoded)
			env.applyStatusTransition(id, store.MilestoneStatus(decoded.Status), decoded.Note)
			return http.StatusBadGateway, `{}`
		}
		return env.respondAPI(req)
	})
	rec := postWorkspaceForm(env.Mux, env.statusPath(env.PebbleID),
		statusForm(token, action, "overview", "pebble note", true), true, env.Cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "did not confirm whether the status change was recorded")
	assert.Equal(t, 1, statusWriteCount(env))

	check := deliveryWriteGet(env.Mux, env.pagePath(env.PebbleID)+"?check=status", true, env.Cookie)
	require.Equal(t, http.StatusOK, check.Code)
	checked := check.Body.String()
	assert.Contains(t, checked, "P1 Workspace shell")
	assert.Contains(t, checked, "Container checked")
	_, checkedAction := statusFormValues(t, checked)
	assert.Equal(t, "partial", checkedAction)
	assert.Equal(t, store.MilestoneStatusInProgress, env.statusOf(env.PebbleID))
	assert.Equal(t, 1, statusWriteCount(env), "the check never replays the write")
}

func TestContainerStatusCommittedRefreshFailuresKeepRecoveryGate(t *testing.T) {
	cases := []struct {
		name   string
		breakR func(env *deliveryWriteEnv)
		clearR func(env *deliveryWriteEnv)
	}{
		{"history read", func(e *deliveryWriteEnv) { e.setHistoryErr(errDeliveryReadFailed) }, func(e *deliveryWriteEnv) { e.setHistoryErr(nil) }},
		{"task read", func(e *deliveryWriteEnv) { e.setTasksErr(errDeliveryReadFailed) }, func(e *deliveryWriteEnv) { e.setTasksErr(nil) }},
		{"breakdown read", func(e *deliveryWriteEnv) { e.setBreakdownErr(e.MilestoneID, errDeliveryReadFailed) }, func(e *deliveryWriteEnv) { e.setBreakdownErr(e.MilestoneID, nil) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newDeliveryWriteEnv(t)
			body := statusReportBody(t, env, env.MilestoneID, "", true)
			token, action := statusFormValues(t, body)
			env.API.onRequest(func(req recordedRequest) (int, string) {
				if id, ok := pathContainerAction(req.Path, "status"); ok {
					var decoded struct {
						Status string  `json:"status"`
						Note   *string `json:"note"`
					}
					_ = json.Unmarshal(req.Body, &decoded)
					env.applyStatusTransition(id, store.MilestoneStatus(decoded.Status), decoded.Note)
					tc.breakR(env)
					return http.StatusCreated, fmt.Sprintf(`{"id":%q}`, uuid.NewString())
				}
				return env.respondAPI(req)
			})
			rec := postWorkspaceForm(env.Mux, env.statusPath(env.MilestoneID),
				statusForm(token, action, "overview", "committed note", true), true, env.Cookie)
			require.Equal(t, http.StatusOK, rec.Code)
			out := rec.Body.String()
			assert.Contains(t, out, "was recorded, but this container could not be fully refreshed")
			assert.Contains(t, out, `data-krill="container-report-check"`)
			assert.NotContains(t, out, "Started work on")
			assert.NotContains(t, out, `data-krill="container-report-form"`)
			assert.Equal(t, 1, statusWriteCount(env))

			tc.clearR(env)
			check := deliveryWriteGet(env.Mux, env.pagePath(env.MilestoneID)+"?check=status", true, env.Cookie)
			require.Equal(t, http.StatusOK, check.Code)
			checked := check.Body.String()
			assert.Contains(t, checked, "Container checked")
			assert.Contains(t, checked, `data-krill="container-report-form"`)
			_, checkedAction := statusFormValues(t, checked)
			assert.Equal(t, "partial", checkedAction)
			assert.Equal(t, 1, statusWriteCount(env), "the check never writes")
		})
	}
}
