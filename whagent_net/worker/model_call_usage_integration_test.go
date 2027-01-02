//go:build integration

// See //whagent_net/session:session_integration_test's BUILD comment for
// why this file only builds under the "integration" tag (real Postgres via
// dbtest, requires Docker) and is excluded from `bazel test //...`.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/openai/openai-go/v2/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

// modelCallUsageTestServer answers every chat completion with one assistant
// message and a provider-reported cost of costUSD, so CallModel's usage
// comes from the response and needs no price table.
func modelCallUsageTestServer(t *testing.T, costUSD float64) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		body := `{"id":"g","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"server_tool_use_details":{"web_search_requests":1},"cost":` + jsonFloat(costUSD) + `}}`
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return ts
}

// jsonFloat renders f as a JSON number for the fake provider's cost field.
func jsonFloat(f float64) string {
	raw, _ := json.Marshal(f)
	return string(raw)
}

// appendModelCallUsageUserMessage appends one user message to sessionID's
// transcript for turn and returns its event ID, the input CallModel reads.
func appendModelCallUsageUserMessage(t *testing.T, ctx context.Context, store *session.Store, sessionID uuid.UUID, turn int) uuid.UUID {
	t.Helper()
	payload, err := marshalMessagePayload(llm.Message{Role: llm.RoleUser, Content: "question"})
	require.NoError(t, err)
	ev, err := store.Transcript().Append(ctx, sessionID, turn, events.EventTypeUserMessage, payload)
	require.NoError(t, err)
	return ev.EventID
}

// TestActivities_CallModel_RecordsResponseCostOnArrival proves the on-arrival
// write: with an open agent assignment, a response's cost is in
// model_call_usage and folded into turn_usage as CallModel returns, before
// any commit, and the result says so (UsageRecorded) so the commit does not
// add it again.
func TestActivities_CallModel_RecordsResponseCostOnArrival(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	ts := modelCallUsageTestServer(t, 0.004)
	a := &Activities{Store: store, LLM: llm.NewClient("k", ts.URL)}

	sess := newTestSessionRow(t, ctx, store)
	def := &session.AgentDefinition{AgentID: "model-call-usage-agent", Model: strPtrW("test-model"), MaxTurns: 10}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))

	eventID := appendModelCallUsageUserMessage(t, ctx, store, sess.SessionID, 1)
	res, err := a.CallModel(ctx, CallModelInput{
		SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{eventID}, Model: "test-model",
	})
	require.NoError(t, err)
	assert.True(t, res.UsageRecorded, "a response written on arrival must report UsageRecorded")

	var rows int
	var callCost float64
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(SUM(cost_usd), 0)::float8 FROM model_call_usage WHERE session_id = $1 AND turn = 1
	`, sess.SessionID).Scan(&rows, &callCost))
	assert.Equal(t, 1, rows, "one response must record one model_call_usage row")
	assert.InDelta(t, 0.004, callCost, 0.0000001)

	total, err := store.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.InDelta(t, 0.004, total, 0.0000001, "the response's cost must be in turn_usage before any commit")
}

// TestActivities_CallModel_UnrecordedWhenNoOpenAssignment proves the
// fallback: when the on-arrival write fails (here, no open agent assignment),
// CallModel still returns the response and does not fail the activity, which
// would buy the call again. It reports UsageRecorded false so the turn's
// commit adds the cost instead.
func TestActivities_CallModel_UnrecordedWhenNoOpenAssignment(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	ts := modelCallUsageTestServer(t, 0.004)
	a := &Activities{Store: store, LLM: llm.NewClient("k", ts.URL)}

	sess := newTestSessionRow(t, ctx, store)
	eventID := appendModelCallUsageUserMessage(t, ctx, store, sess.SessionID, 1)

	res, err := a.CallModel(ctx, CallModelInput{
		SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{eventID}, Model: "test-model",
	})
	require.NoError(t, err, "a failed usage write must not fail the activity")
	assert.False(t, res.UsageRecorded, "a response that could not be written must report UsageRecorded false")
	assert.Equal(t, "ok", res.Response.Message.Content, "the response itself must still be returned")

	var rows int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM model_call_usage WHERE session_id = $1`, sess.SessionID).Scan(&rows))
	assert.Equal(t, 0, rows)
}

// modelCallUsageBody renders a chat completion answering with content and a
// provider-reported cost of costUSD.
func modelCallUsageBody(content string, costUSD float64) string {
	return `{"id":"g","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":` +
		strconv.Quote(content) + `}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"server_tool_use_details":{"web_search_requests":1},"cost":` + jsonFloat(costUSD) + `}}`
}

// modelCallUsageNoChoicesBody renders a response the provider charged for but
// the client cannot use (no choices), which llm.Client returns as an error
// carrying the response's usage.
func modelCallUsageNoChoicesBody(costUSD float64) string {
	return `{"id":"g","object":"chat.completion","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"server_tool_use_details":{"web_search_requests":1},"cost":` +
		jsonFloat(costUSD) + `}}`
}

// modelCallUsageAssignedSession makes a session with an open agent assignment
// and one user message on turn 1, returning the session and that message's ID.
func modelCallUsageAssignedSession(t *testing.T, ctx context.Context, store *session.Store, agentID string) (*session.Session, uuid.UUID) {
	t.Helper()
	sess := newTestSessionRow(t, ctx, store)
	def := &session.AgentDefinition{AgentID: agentID, Model: strPtrW("test-model"), MaxTurns: 10}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	return sess, appendModelCallUsageUserMessage(t, ctx, store, sess.SessionID, 1)
}

func TestActivities_CallModel_UnusableResponseReturnsUnrecordedCharge(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	url, _ := usageE2EProvider(t, usageE2EBody(modelCallUsageNoChoicesBody(0.003)))
	a := &Activities{Store: store, LLM: llm.NewClient("k", url)}
	sess := newTestSessionRow(t, ctx, store) // no open agent assignment: every write fails
	eventID := appendModelCallUsageUserMessage(t, ctx, store, sess.SessionID, 1)

	res, err := a.CallModel(ctx, CallModelInput{SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{eventID}, Model: "test-model"})
	require.NoError(t, err, "a failed usage write must not retry the provider call")
	assert.NotEmpty(t, res.Failure)
	assert.False(t, res.UsageRecorded)
	require.NotNil(t, res.Response.Usage.ProviderCostUSD)
	assert.Equal(t, llm.CostUSD(3000), *res.Response.Usage.ProviderCostUSD)
}

type modelUsageRoundTripper func(*http.Request) (*http.Response, error)

func (f modelUsageRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type modelUsageLateBody struct {
	io.ReadCloser
	beforeRead func() error
}

func (b *modelUsageLateBody) Read(p []byte) (int, error) {
	if b.beforeRead != nil {
		err := b.beforeRead()
		b.beforeRead = nil
		if err != nil {
			return 0, err
		}
	}
	return b.ReadCloser.Read(p)
}

func TestActivities_CallModel_ResponseAfterStopIsRecorded(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess, eventID := modelCallUsageAssignedSession(t, ctx, store, "after-stop-agent")
	requestCtx, stop := context.WithCancel(ctx)
	defer stop()
	transport := modelUsageRoundTripper(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body: &modelUsageLateBody{
				ReadCloser: io.NopCloser(strings.NewReader(modelCallUsageBody("late", 0.004))),
				beforeRead: func() error {
					// Stop lands after headers but before the SDK reads the response body.
					err := store.Sessions().UpdateStatus(ctx, sess.SessionID, session.StatusStopped, nil)
					stop()
					return err
				},
			},
		}, nil
	})
	a := &Activities{Store: store, LLM: llm.NewClient("k", "http://unused.test", option.WithHTTPClient(&http.Client{Transport: transport}))}
	res, err := a.CallModel(requestCtx, CallModelInput{SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{eventID}, Model: "test-model"})
	require.NoError(t, err)
	require.ErrorIs(t, requestCtx.Err(), context.Canceled)
	require.True(t, res.UsageRecorded, "a response returned after Stop must still be recorded")
	assertUsageE2EEveryResponseOnce(t, usageE2EResult{store: store, db: db, sessionID: sess.SessionID}, 0.004, 1, 1, 1)
}

func TestActivities_WorkerKilledAfterRecordBeforeCommit(t *testing.T) {
	ctx := context.Background()
	if dsn := os.Getenv("WHAGENT_TEST_USAGE_WORKER_DSN"); dsn != "" {
		pool, err := pgxpool.New(ctx, dsn)
		require.NoError(t, err)
		defer pool.Close()
		a := &Activities{Store: session.New(pool, nil), LLM: llm.NewClient("k", os.Getenv("WHAGENT_TEST_USAGE_WORKER_URL"))}
		in := CallModelInput{SessionID: uuid.MustParse(os.Getenv("WHAGENT_TEST_USAGE_SESSION")), Turn: 1,
			EventIDs: []uuid.UUID{uuid.MustParse(os.Getenv("WHAGENT_TEST_USAGE_USER_EVENT"))}, Model: "test-model"}
		res, err := a.CallModel(ctx, in)
		require.NoError(t, err)
		require.True(t, res.UsageRecorded)
		// Keep the result local: the parent kills us before we can acknowledge it.
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}

	store, db := newTestStore(t)
	url, calls := usageE2EProvider(t, usageE2EBody(modelCallUsageBody("first", 0.004)), usageE2EBody(modelCallUsageBody("retry", 0.006)))
	sess, eventID := modelCallUsageAssignedSession(t, ctx, store, "worker-killed-agent")
	bin, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(bin, "-test.run=^TestActivities_WorkerKilledAfterRecordBeforeCommit$")
	cmd.Env = append(os.Environ(),
		"WHAGENT_TEST_USAGE_WORKER_DSN="+db.ConnString, "WHAGENT_TEST_USAGE_WORKER_URL="+url,
		"WHAGENT_TEST_USAGE_SESSION="+sess.SessionID.String(), "WHAGENT_TEST_USAGE_USER_EVENT="+eventID.String())
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer stdin.Close()
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	require.Eventually(t, func() bool {
		total, err := store.Usage().SumCost(ctx, sess.SessionID)
		return err == nil && total == 0.004
	}, 5*time.Second, 20*time.Millisecond, "child should record the response before it is killed")
	require.NoError(t, cmd.Process.Kill())
	require.Error(t, cmd.Wait())
	require.False(t, cmd.ProcessState.Exited(), "expected process kill, child output: %s", output.String())

	// Restart with an independent connection pool, then retry the interrupted call.
	pool, err := pgxpool.New(ctx, db.ConnString)
	require.NoError(t, err)
	defer pool.Close()
	restarted := &Activities{Store: session.New(pool, nil), LLM: llm.NewClient("k", url)}
	usage := usageE2EResult{store: restarted.Store, db: db, sessionID: sess.SessionID}
	assertUsageE2EEveryResponseOnce(t, usage, 0.004, 1, 1, 1)
	in := CallModelInput{SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{eventID}, Model: "test-model"}
	res, err := restarted.CallModel(ctx, in)
	require.NoError(t, err)
	require.True(t, res.UsageRecorded)
	_, err = restarted.CommitTurn(ctx, CommitTurnInput{SessionID: in.SessionID, Turn: in.Turn, Model: in.Model, Response: res.Response, UsageRecorded: res.UsageRecorded})
	require.NoError(t, err)
	assert.Equal(t, int64(2), calls.Load())
	assertUsageE2EEveryResponseOnce(t, usage, 0.010, 2, 2, 1)
}

// modelCallUsageSchema is a one-field object schema the correction loop
// validates candidates against.
func modelCallUsageSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{
		Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{
				{Name: "text", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true},
			},
		},
	}
}
