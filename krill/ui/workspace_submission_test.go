package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/store"
)

// TestWorkspaceAnswerBrowser is opt-in because it needs Playwright, Chrome and the UI's pinned CDN assets.
// Run with KRILL_ANSWER_BROWSER=1 and NODE_PATH pointing to Playwright's node_modules.
func TestWorkspaceAnswerBrowser(t *testing.T) {
	if os.Getenv("KRILL_ANSWER_BROWSER") != "1" {
		t.Skip("set KRILL_ANSWER_BROWSER=1 for the local browser fixture")
	}
	modes := []string{"success", "refused", "unknown", "unrefreshed", "reader", "success"}
	for i, theme := range []string{"light", "night", "oled"} {
		for j, width := range []int{390, 1440} {
			for _, js := range []bool{true, false} {
				mode := modes[2*i+j]
				t.Run(theme+"/"+strconv.Itoa(width)+"/js="+strconv.FormatBool(js)+"/"+mode, func(t *testing.T) {
					checkWorkspaceAnswerInBrowser(t, theme, width, js, mode)
				})
			}
		}
	}
	for _, theme := range []string{"light", "night", "oled"} {
		for _, width := range []int{390, 1440} {
			for _, js := range []bool{true, false} {
				t.Run(theme+"/"+strconv.Itoa(width)+"/js="+strconv.FormatBool(js)+"/changed", func(t *testing.T) {
					checkWorkspaceAnswerInBrowser(t, theme, width, js, "changed")
				})
			}
		}
	}
}

func checkWorkspaceAnswerInBrowser(t *testing.T, theme string, width int, js bool, mode string) {
	t.Helper()
	env := newDesignWriteEnv(t)
	// The fixture already seeds round #1 with both open questions; add the
	// rest of the long history so the timeline stays lengthy without
	// duplicating that anchor.
	for i := 2; i <= 20; i++ {
		ev := store.RevisionEvent{SessionID: env.SessionID, SeqNo: i, EventType: store.EventTypeAnswer}
		env.Events.applyAnswer(env.SessionID, ev)
	}
	if mode == "reader" {
		env.App.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
	}
	delayCheck := mode == "unknown" || mode == "unrefreshed"
	var changedOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery == "check=answer" && delayCheck {
			time.Sleep(600 * time.Millisecond)
			env.Events.mu.Lock()
			env.Events.openQuestionsErr = nil
			env.Events.mu.Unlock()
		}
		if mode == "changed" && r.Method == http.MethodPost {
			// Let the browser observe the composer's loading state before the
			// review refusal returns.
			time.Sleep(400 * time.Millisecond)
		}
		if mode == "changed" && r.Method == http.MethodGet &&
			r.URL.Path == designSessionPath(env.ProductID, env.SessionID) && r.URL.RawQuery == "" {
			rec := httptest.NewRecorder()
			env.Mux.ServeHTTP(rec, r)
			changedOnce.Do(func() {
				env.Events.applyAnswer(env.SessionID, store.RevisionEvent{
					ID: uuid.New(), SessionID: env.SessionID, SeqNo: 22, EventType: store.EventTypeAnswer,
					OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
						QuestionID: testClosedQuestion, Text: testClosedQuestionText, Blocking: true,
					}}},
				})
			})
			for name, values := range rec.Header() {
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		env.Mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	env.App.workspaceOrigin = server.URL
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if !strings.HasSuffix(req.Path, "/revision-events") {
			return 0, ""
		}
		time.Sleep(600 * time.Millisecond)
		if mode == "refused" {
			return http.StatusConflict, `{}`
		}
		round := decodeAnswerRound(t, req.Body)
		var opened []store.OpenQuestionOpened
		for _, q := range round.OpenQuestionsDelta.Opened {
			opened = append(opened, store.OpenQuestionOpened{QuestionID: q.QuestionID, Text: q.Text})
		}
		env.Events.applyAnswer(env.SessionID, store.RevisionEvent{SessionID: env.SessionID, SeqNo: 21, EventType: store.EventTypeAnswer,
			OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: opened, Resolved: round.OpenQuestionsDelta.Resolved}})
		if delayCheck {
			env.Events.mu.Lock()
			env.Events.openQuestionsErr = errors.New("fixture read not refreshed yet")
			env.Events.mu.Unlock()
		}
		if mode == "unknown" {
			return http.StatusBadGateway, `{}`
		}
		return http.StatusCreated, `{}`
	})
	cmd := exec.Command("node", "testdata/workspace_answer_browser.cjs")
	cmd.Env = append(os.Environ(), "ANSWER_URL="+server.URL+designSessionPath(env.ProductID, env.SessionID),
		"ANSWER_COOKIE_NAME="+env.Cookie.Name, "ANSWER_COOKIE_VALUE="+env.Cookie.Value,
		"ANSWER_THEME="+theme, "ANSWER_WIDTH="+strconv.Itoa(width), "ANSWER_JS="+strconv.FormatBool(js), "ANSWER_MODE="+mode)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	if mode == "reader" {
		require.Empty(t, env.API.recorded())
		return
	}
	if mode == "changed" {
		require.Empty(t, answerWriteRequests(env.API), "a changed selection must write nothing")
		return
	}
	writes := answerWriteRequests(env.API)
	require.Len(t, writes, 1)
	round := decodeAnswerRound(t, writes[0].Body)
	assert.Equal(t, []string{testClosedQuestion}, round.OpenQuestionsDelta.Resolved)
	require.Len(t, round.OpenQuestionsDelta.Opened, 1)
	assert.Equal(t, "Checked by keyboard in a local fixture.", round.OpenQuestionsDelta.Opened[0].Text)
	assert.False(t, round.OpenQuestionsDelta.Opened[0].Blocking)
}

func answerFixtureForm(env *designWriteEnv, draft string) url.Values {
	return url.Values{"workspace_intent": {env.Intent}, "follow_up": {draft}, "resolve": {testClosedQuestion}}
}

func answerFixtureCheck(env *designWriteEnv, query string, hx bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, designSessionPath(env.ProductID, env.SessionID)+query, nil)
	req.AddCookie(env.Cookie)
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	env.Mux.ServeHTTP(rec, req)
	return rec
}

func TestWorkspaceAnswerRefusesIneligibleRequests(t *testing.T) {
	for _, name := range []string{"reader", "approved", "wrong port", "wrong scheme", "conflicting referer", "missing origin evidence", "extra field", "query field", "other product", "other session", "foreign scope"} {
		t.Run(name, func(t *testing.T) {
			env := newDesignWriteEnv(t)
			acceptAnswerRounds(t, env)
			path := designSessionPath(env.ProductID, env.SessionID) + "/answers"
			form := answerFixtureForm(env, "Only the selected session is eligible.")
			head := http.Header{"Origin": {workspaceTestOrigin}}
			switch name {
			case "reader":
				env.App.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
				page := answerFixtureCheck(env, "", false)
				require.Equal(t, http.StatusOK, page.Code)
				assert.Contains(t, page.Body.String(), testClosedQuestionText)
				assert.NotContains(t, page.Body.String(), `name="resolve"`)
				assert.NotContains(t, page.Body.String(), `name="follow_up"`)
			case "approved":
				env.Sessions.stage = store.StageApproved
				env.App.designSessions = env.Sessions
				form.Del("resolve") // Text-only submissions must also recheck stage.
			case "wrong port":
				head.Set("Origin", workspaceTestOrigin+":8080")
			case "wrong scheme":
				head.Set("Origin", "https://krill-ui.test")
			case "conflicting referer":
				head.Set("Referer", "http://another.test/design")
			case "missing origin evidence":
				head.Del("Origin")
			case "extra field":
				form.Set("actor", "unexpected fixture field")
			case "query field":
				path += "?unexpected=fixture"
			case "other product":
				path = designSessionPath(testScopeID, env.SessionID) + "/answers"
			case "other session":
				other := uuid.New()
				env.Sessions.byID[other] = store.DesignSession{ID: other, ProductID: env.ProductID, OpeningSubmission: "Other session fixture"}
				path = designSessionPath(env.ProductID, other) + "/answers"
			case "foreign scope":
				env.App.spec = scopedProductsReader{products: []store.Product{{ID: testScopeID, Name: "krill"}}}
			}
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
			req.Header = head
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("HX-Request", "true")
			req.AddCookie(env.Cookie)
			rec := httptest.NewRecorder()
			env.Mux.ServeHTTP(rec, req)
			require.Empty(t, env.API.recorded(), "reject before minting a write session")
			assert.NotContains(t, rec.Body.String(), "Other session fixture")
			assertNoSuccessConfirmation(t, rec, true)
		})
	}
}

func TestWorkspaceAnswerPendingFormDoesNotRepeat(t *testing.T) {
	env := newDesignWriteEnv(t)
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	env.API.onRequest(func(req recordedRequest) (int, string) {
		if !strings.HasSuffix(req.Path, "/revision-events") {
			return 0, ""
		}
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
		return http.StatusCreated, `{}`
	})
	path := designSessionPath(env.ProductID, env.SessionID) + "/answers"
	form := answerFixtureForm(env, "One write while the response is pending.")
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- postWorkspaceForm(env.Mux, path, form, false, env.Cookie) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture write did not start")
	}
	pendingCheck := answerFixtureCheck(env, "?check=answer", false)
	assert.NotContains(t, pendingCheck.Body.String(), `name="workspace_intent"`)
	repeat := make(chan *httptest.ResponseRecorder, 1)
	go func() { repeat <- postWorkspaceForm(env.Mux, path, form, false, env.Cookie) }()
	select {
	case rec := <-repeat:
		assert.Contains(t, rec.Body.String(), "An answer is still being sent")
		assertNoSuccessConfirmation(t, rec, false)
	case <-time.After(5 * time.Second):
		t.Fatal("repeat request waited for the pending write")
	}
	close(release)
	require.Equal(t, http.StatusSeeOther, (<-done).Code)
	postWorkspaceForm(env.Mux, path, form, false, env.Cookie)
	require.Len(t, answerWriteRequests(env.API), 1)
}

func TestWorkspaceAnswerReadBeforeRetry(t *testing.T) {
	for _, outcome := range []struct {
		name     string
		status   int
		feedback string
	}{
		{"unconfirmed response", http.StatusBadGateway, "did not confirm whether the answer was recorded"},
		{"confirmed without refresh", http.StatusCreated, "answer was recorded, but this session could not be fully refreshed"},
	} {
		for _, hx := range []bool{false, true} {
			mode := "native"
			if hx {
				mode = "htmx"
			}
			t.Run(outcome.name+"/"+mode, func(t *testing.T) {
				env := newDesignWriteEnv(t)
				const draft = "A durable answer in the disposable fixture."
				env.API.onRequest(func(req recordedRequest) (int, string) {
					if !strings.HasSuffix(req.Path, "/revision-events") {
						return 0, ""
					}
					env.Events.applyAnswer(env.SessionID, store.RevisionEvent{SessionID: env.SessionID, EventType: store.EventTypeAnswer, OpenQuestionsDelta: store.OpenQuestionsDelta{
						Opened: []store.OpenQuestionOpened{{QuestionID: "q-durable-fixture", Text: draft}}, Resolved: []string{testClosedQuestion},
					}})
					env.Events.mu.Lock()
					env.Events.openQuestionsErr = errors.New("fixture read unavailable")
					env.Events.mu.Unlock()
					return outcome.status, `{}`
				})
				path := designSessionPath(env.ProductID, env.SessionID) + "/answers"
				old := answerFixtureForm(env, draft)
				post := func() *httptest.ResponseRecorder { return postWorkspaceForm(env.Mux, path, old, hx, env.Cookie) }
				res := post()
				require.Equal(t, http.StatusOK, res.Code)
				assert.Contains(t, res.Body.String(), outcome.feedback)
				assert.NotContains(t, res.Body.String(), "Not saved")
				assertNoSuccessConfirmation(t, res, hx)
				assert.NotContains(t, res.Body.String(), `name="workspace_intent"`)
				assert.Contains(t, res.Body.String(), "?check=answer")
				post()
				failed := answerFixtureCheck(env, "?check=answer", hx)
				require.Equal(t, http.StatusOK, failed.Code)
				assert.Contains(t, failed.Body.String(), outcome.feedback)
				assert.NotContains(t, failed.Body.String(), `name="workspace_intent"`)
				env.Events.mu.Lock()
				env.Events.openQuestionsErr = nil
				env.Events.mu.Unlock()
				plain := answerFixtureCheck(env, "", false)
				assert.NotContains(t, plain.Body.String(), `name="workspace_intent"`, "ordinary reload is not a fresh check")
				checked := answerFixtureCheck(env, "?check=answer", hx)
				require.Equal(t, http.StatusOK, checked.Code)
				body := checked.Body.String()
				assert.Contains(t, body, "Session checked.")
				assert.Contains(t, body, draft, "show the committed history, not a second POST")
				assert.NotContains(t, body, `value="`+testClosedQuestion+`"`)
				input := regexp.MustCompile(`<input[^>]*name="workspace_intent"[^>]*>`).FindString(body)
				require.NotEmpty(t, input)
				assert.NotContains(t, input, env.Intent, "fresh eligibility must not revive the old form")
				post()
				require.Len(t, answerWriteRequests(env.API), 1)
			})
		}
	}
}
