//go:build integration

// M12 end-to-end verification: immutable context chain, cold archive
// round-trip, warm cache read, constant workflow-history boundary payloads,
// symmetric artifact event back-links, run_python context/artifact mounts,
// and >50 structured artifact context entries.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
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
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/libs/go/monty"
	pb "github.com/whale-net/everything/libs/go/monty/protos"
	"github.com/whale-net/everything/libs/go/whagent"
	"github.com/whale-net/everything/whagent_net/api/persona"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

// TestM12_E2E_ImmutableContextChain exercises immutable record writes, bulk
// order/dedup + NotFound, and the cycle/hop/byte chain-limit errors.
func TestM12_E2E_ImmutableContextChain(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)

	root, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID,
		Kind:      "turn.context",
		Payload:   []byte("root-payload"),
	})
	require.NoError(t, err)
	child, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID:    sess.SessionID,
		Kind:         "turn.context",
		ParentHeadID: &root.ID,
		Payload:      []byte("child-payload"),
	})
	require.NoError(t, err)
	grandchild, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID:    sess.SessionID,
		Kind:         "turn.context",
		ParentHeadID: &child.ID,
		Payload:      []byte("grandchild-payload"),
	})
	require.NoError(t, err)

	// Verbatim payload round-trip; records are immutable by construction.
	got, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{root.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, root.Payload, got[0].Payload)
	assert.Equal(t, root.SHA256, got[0].SHA256)
	assert.Equal(t, root.ByteSize, got[0].ByteSize)

	// Bulk order + dedup: request order wins, duplicates collapse.
	bulk, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{
		grandchild.ID, root.ID, grandchild.ID, child.ID, root.ID,
	})
	require.NoError(t, err)
	require.Len(t, bulk, 3)
	assert.Equal(t, []uuid.UUID{grandchild.ID, root.ID, child.ID}, []uuid.UUID{bulk[0].ID, bulk[1].ID, bulk[2].ID})

	missing := uuid.New()
	_, err = store.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{root.ID, missing})
	var notFound *session.ErrContextNotFound
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, []uuid.UUID{missing}, notFound.MissingIDs)

	// Head chain resolves oldest-first.
	chain, err := store.Context().ResolveHeadChain(ctx, sess.SessionID, grandchild.ID, session.DefaultChainLimits())
	require.NoError(t, err)
	require.Len(t, chain, 3)
	assert.Equal(t, []uuid.UUID{root.ID, child.ID, grandchild.ID}, []uuid.UUID{chain[0].ID, chain[1].ID, chain[2].ID})

	// Traversal depth and byte bounds.
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, grandchild.ID, session.ChainLimits{MaxHops: 1})
	require.ErrorIs(t, err, session.ErrContextChainLimitExceeded)
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, grandchild.ID, session.ChainLimits{MaxBytes: int64(len("root-payload"))})
	require.ErrorIs(t, err, session.ErrContextChainLimitExceeded)

	// Cycle detection: turning the root's parent into the grandchild creates
	// a loop that no public write API can produce, so force it directly.
	_, err = db.Pool.Exec(ctx, `UPDATE context_record SET parent_head_id = $1 WHERE id = $2`, grandchild.ID, root.ID)
	require.NoError(t, err)
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, child.ID, session.DefaultChainLimits())
	require.True(t, errors.Is(err, session.ErrContextCycle), "expected cycle error, got %v", err)
}

// TestM12_E2E_ContextColdArchiveRoundTrip verifies the sibling cold object
// shape, identity after hot trim, and that the transcript archive key is
// untouched.
func TestM12_E2E_ContextColdArchiveRoundTrip(t *testing.T) {
	ctx := context.Background()
	baseStore, db := newTestStore(t)
	s3Client, objects, mu := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newTestSessionRow(t, ctx, baseStore)

	rootPayload := []byte{0x00, 0xff, 0xfe, 'r', 'o', 'o', 't', '\n', 0x00}
	root, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID,
		Kind:      "turn.input",
		Payload:   rootPayload,
	})
	require.NoError(t, err)
	child, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID:    sess.SessionID,
		Kind:         "tool.result",
		ParentHeadID: &root.ID,
		Payload:      []byte("child-payload"),
	})
	require.NoError(t, err)
	ids := []uuid.UUID{root.ID, child.ID}

	require.NoError(t, store.Context().ArchiveSessionRecords(ctx, sess.SessionID))

	contextKey := session.ContextArchiveObjectKey(sess.SessionID)
	assert.Equal(t, fmt.Sprintf("sessions/%s/context.jsonl.gz", sess.SessionID), contextKey)
	mu.Lock()
	var contextObjectFound, transcriptObjectFound bool
	for path := range objects {
		if strings.HasSuffix(path, "/"+contextKey) {
			contextObjectFound = true
		}
		if strings.HasSuffix(path, fmt.Sprintf("/sessions/%s.jsonl.gz", sess.SessionID)) {
			transcriptObjectFound = true
		}
	}
	mu.Unlock()
	assert.True(t, contextObjectFound, "cold context object must exist at the sibling key")
	assert.False(t, transcriptObjectFound, "LB1: context archive must never touch the transcript cold object")

	idx, err := store.ContextArchive().Get(ctx, sess.SessionID)
	require.NoError(t, err)
	require.NotNil(t, idx)
	assert.Equal(t, contextKey, idx.S3Key)
	assert.Equal(t, int64(2), idx.RecordCount)

	trimmed, err := store.ContextArchive().TrimHot(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), trimmed)
	require.NoError(t, store.ContextArchive().MarkHotTrimmed(ctx, sess.SessionID))

	var hotCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM context_record WHERE session_id = $1
	`, sess.SessionID).Scan(&hotCount))
	assert.Zero(t, hotCount)

	coldOnly := session.New(db.Pool, nil, session.WithS3(s3Client))
	fromCold, err := coldOnly.Context().GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	require.Len(t, fromCold, 2)
	assert.Equal(t, root.ID, fromCold[0].ID)
	assert.Equal(t, root.Kind, fromCold[0].Kind)
	assert.Equal(t, rootPayload, fromCold[0].Payload)
	assert.Equal(t, root.SHA256, fromCold[0].SHA256)
	assert.Equal(t, root.ByteSize, fromCold[0].ByteSize)
	assert.Equal(t, child.ID, fromCold[1].ID)
	require.NotNil(t, fromCold[1].ParentHeadID)
	assert.Equal(t, root.ID, *fromCold[1].ParentHeadID)
	assert.True(t, root.CreatedAt.Equal(fromCold[0].CreatedAt))

	coldChain, err := coldOnly.Context().ResolveHeadChain(ctx, sess.SessionID, child.ID, session.DefaultChainLimits())
	require.NoError(t, err)
	require.Len(t, coldChain, 2)
	assert.Equal(t, root.ID, coldChain[0].ID)
	assert.Equal(t, child.ID, coldChain[1].ID)
}

// m12CountingContextStore counts backing-store invocations so a warm cache
// read can prove zero DB/S3 traffic.
type m12CountingContextStore struct {
	backing session.ContextStore
	mu      sync.Mutex
	calls   map[string]int
}

func newM12CountingContextStore(backing session.ContextStore) *m12CountingContextStore {
	return &m12CountingContextStore{backing: backing, calls: map[string]int{}}
}

func (s *m12CountingContextStore) record(method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[method]++
}

func (s *m12CountingContextStore) totalCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, n := range s.calls {
		total += n
	}
	return total
}

func (s *m12CountingContextStore) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = map[string]int{}
}

func (s *m12CountingContextStore) PutRecord(ctx context.Context, in session.PutContextRecordInput) (session.ContextRecord, error) {
	s.record("PutRecord")
	return s.backing.PutRecord(ctx, in)
}

func (s *m12CountingContextStore) GetRecordsByIDs(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]session.ContextRecord, error) {
	s.record("GetRecordsByIDs")
	return s.backing.GetRecordsByIDs(ctx, sessionID, ids)
}

func (s *m12CountingContextStore) ResolveHeadChain(ctx context.Context, sessionID, headID uuid.UUID, limits session.ChainLimits) ([]session.ContextRecord, error) {
	s.record("ResolveHeadChain")
	return s.backing.ResolveHeadChain(ctx, sessionID, headID, limits)
}

func (s *m12CountingContextStore) ArchiveSessionRecords(ctx context.Context, sessionID uuid.UUID) error {
	s.record("ArchiveSessionRecords")
	return s.backing.ArchiveSessionRecords(ctx, sessionID)
}

// TestM12_E2E_WarmCachedBulkReadZeroBackingCalls proves a fully warm cache
// serves bulk reads without touching Postgres or S3.
func TestM12_E2E_WarmCachedBulkReadZeroBackingCalls(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)

	counting := newM12CountingContextStore(store.Context())
	cached := session.NewCachingContextStore(counting, session.NewContextCache(session.DefaultContextCacheConfig()))

	ids := make([]uuid.UUID, 3)
	for i := range ids {
		rec, err := cached.PutRecord(ctx, session.PutContextRecordInput{
			SessionID: sess.SessionID,
			Kind:      "turn.context",
			Payload:   []byte(fmt.Sprintf("warm-%d", i)),
		})
		require.NoError(t, err)
		ids[i] = rec.ID
	}
	require.Equal(t, 3, counting.totalCalls(), "three writes should hit the backing store")

	counting.reset()
	for i := 0; i < 2; i++ {
		got, err := cached.GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{ids[2], ids[0], ids[1], ids[0]})
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, []uuid.UUID{ids[2], ids[0], ids[1]}, []uuid.UUID{got[0].ID, got[1].ID, got[2].ID})
	}
	assert.Zero(t, counting.totalCalls(), "a fully warm bulk read must perform zero DB/S3 calls")
	assert.Equal(t, uint64(6), cached.Cache().Stats().Hits)
}

// m12BoundaryRecorder captures every activity boundary payload so a workflow
// can be checked for transcript-sized leakage into history.
type m12BoundaryRecorder struct {
	mu      sync.Mutex
	entries []m12BoundaryEntry
}

type m12BoundaryEntry struct {
	name    string
	dir     string
	payload []byte
}

func (r *m12BoundaryRecorder) record(name, dir string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		raw = []byte(fmt.Sprintf("<marshal error: %v>", err))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, m12BoundaryEntry{name: name, dir: dir, payload: raw})
}

func (r *m12BoundaryRecorder) totalBytes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, e := range r.entries {
		total += len(e.payload)
	}
	return total
}

func (r *m12BoundaryRecorder) maxEntryBytes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	max := 0
	for _, e := range r.entries {
		if len(e.payload) > max {
			max = len(e.payload)
		}
	}
	return max
}

func (r *m12BoundaryRecorder) raw() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, e := range r.entries {
		b.WriteString(e.name)
		b.WriteByte('.')
		b.WriteString(e.dir)
		b.WriteByte('=')
		b.Write(e.payload)
		b.WriteByte('\n')
	}
	return b.String()
}

// TestM12_E2E_MultiTurnWorkflowHistoryBound verifies NFR1: activity boundary
// payloads stay bounded and transcript-length independent across two turns.
func TestM12_E2E_MultiTurnWorkflowHistoryBound(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)

	model := "test-model"
	def := &session.AgentDefinition{
		AgentID:           "m12-history-agent",
		Model:             &model,
		ToolSet:           []session.ToolServerRef{},
		MaxTurns:          10,
		MaxCostUSD:        10,
		MaxToolIterations: 10,
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	createdDef, err := store.AgentDefinitions().GetCurrent(ctx, def.AgentID)
	require.NoError(t, err)

	run := func(t *testing.T, seedTranscript bool) (*m12BoundaryRecorder, session.Session) {
		t.Helper()
		sess := newTestSessionRow(t, ctx, store)
		require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, createdDef.ID))

		const transcriptSentinel = "M12_TRANSCRIPT_HISTORY_SENTINEL_9d7e2b"
		if seedTranscript {
			payload, err := marshalMessagePayload(llm.Message{
				Role:    llm.RoleAssistant,
				Content: transcriptSentinel + strings.Repeat(" history-row", 80),
			})
			require.NoError(t, err)
			for i := 0; i < 60; i++ {
				_, err := store.Transcript().Append(ctx, sess.SessionID, 1, "assistant_message", payload)
				require.NoError(t, err)
			}
		}

		acts := &Activities{
			Store:        store,
			ContextStore: session.NewCachingContextStore(store.Context(), session.NewContextCache(session.DefaultContextCacheConfig())),
		}
		recorder := &m12BoundaryRecorder{}
		var ts testsuite.WorkflowTestSuite
		env := ts.NewTestWorkflowEnvironment()

		env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveAgentDefinitionResult, error) {
			recorder.record(ActivityResolveAgentDefinition, "in", sessionID)
			res, err := acts.ResolveAgentDefinition(ctx, sessionID)
			recorder.record(ActivityResolveAgentDefinition, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityResolveAgentDefinition})
		env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveIdleTimeoutResult, error) {
			res := ResolveIdleTimeoutResult{EffectiveTimeout: session.DefaultIdleTimeout}
			recorder.record(ActivityResolveIdleTimeout, "in", sessionID)
			recorder.record(ActivityResolveIdleTimeout, "out", res)
			return res, nil
		}, activity.RegisterOptions{Name: ActivityResolveIdleTimeout})
		env.RegisterActivityWithOptions(func(ctx context.Context, in BuildContextInput) (BuildContextResult, error) {
			recorder.record(ActivityBuildContext, "in", in)
			res, err := acts.BuildContext(ctx, in)
			recorder.record(ActivityBuildContext, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityBuildContext})
		env.RegisterActivityWithOptions(func(ctx context.Context, in ListToolDefinitionsInput) (ListToolDefinitionsResult, error) {
			recorder.record(ActivityListToolDefinitions, "in", in)
			res := ListToolDefinitionsResult{}
			recorder.record(ActivityListToolDefinitions, "out", res)
			return res, nil
		}, activity.RegisterOptions{Name: ActivityListToolDefinitions})
		env.RegisterActivityWithOptions(func(ctx context.Context, in DispatchToolInput) (DispatchToolResult, error) {
			recorder.record(ActivityDispatchTool, "in", in)
			res, err := acts.DispatchTool(ctx, in)
			recorder.record(ActivityDispatchTool, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityDispatchTool})
		env.RegisterActivityWithOptions(func(ctx context.Context, in RunPythonInput) (RunPythonResult, error) {
			recorder.record(ActivityRunPython, "in", in)
			res, err := acts.RunPython(ctx, in)
			recorder.record(ActivityRunPython, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityRunPython})
		env.RegisterActivityWithOptions(func(ctx context.Context, in CommitToolLoopIterationInput) (CommitToolLoopIterationResult, error) {
			recorder.record(ActivityCommitToolLoopIteration, "in", in)
			res, err := acts.CommitToolLoopIteration(ctx, in)
			recorder.record(ActivityCommitToolLoopIteration, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityCommitToolLoopIteration})
		env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTurnInput) (CommitTurnResult, error) {
			recorder.record(ActivityCommitTurn, "in", in)
			res, err := acts.CommitTurn(ctx, in)
			recorder.record(ActivityCommitTurn, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityCommitTurn})
		env.RegisterActivityWithOptions(func(ctx context.Context, in SumCostInput) (SumCostResult, error) {
			recorder.record(ActivitySumCost, "in", in)
			res, err := acts.SumCost(ctx, in)
			recorder.record(ActivitySumCost, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivitySumCost})
		env.RegisterActivityWithOptions(func(ctx context.Context, in UpdateSessionStatusInput) (UpdateSessionStatusResult, error) {
			recorder.record(ActivityUpdateSessionStatus, "in", in)
			res, err := acts.UpdateSessionStatus(ctx, in)
			recorder.record(ActivityUpdateSessionStatus, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityUpdateSessionStatus})
		env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTerminalEventInput) (CommitTerminalEventResult, error) {
			recorder.record(ActivityCommitTerminalEvent, "in", in)
			res, err := acts.CommitTerminalEvent(ctx, in)
			recorder.record(ActivityCommitTerminalEvent, "out", res)
			return res, err
		}, activity.RegisterOptions{Name: ActivityCommitTerminalEvent})
		env.RegisterActivityWithOptions(func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
			recorder.record(ActivityCallModel, "in", in)
			res := CallModelResult{Response: llm.Response{
				Message: llm.Message{Role: llm.RoleAssistant, Content: "bound reply"},
				Usage:   llm.UsageReport{ProviderCostUSD: costPtr(0)},
			}}
			recorder.record(ActivityCallModel, "out", res)
			return res, nil
		}, activity.RegisterOptions{Name: ActivityCallModel})

		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn one"})
		}, time.Second)
		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn two"})
		}, 2*time.Second)
		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow(SignalStop, struct{}{})
		}, 3*time.Second)

		env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: sess.SessionID})
		require.True(t, env.IsWorkflowCompleted())
		require.NoError(t, env.GetWorkflowError())
		return recorder, *sess
	}

	shortRecorder, _ := run(t, false)
	longRecorder, _ := run(t, true)

	const sentinel = "M12_TRANSCRIPT_HISTORY_SENTINEL_9d7e2b"
	assert.NotContains(t, longRecorder.raw(), sentinel, "transcript bodies must never cross the workflow boundary")
	longTotal := longRecorder.totalBytes()
	shortTotal := shortRecorder.totalBytes()
	assert.Less(t, longTotal, shortTotal+2048,
		"workflow-history boundary payloads must stay constant as transcript length grows (short=%d long=%d)", shortTotal, longTotal)
	assert.Less(t, longRecorder.maxEntryBytes(), 4096,
		"no single activity boundary payload may carry transcript-sized data")
}

// TestM12_E2E_ArtifactBackLinksAndLegacySingular proves symmetric tool-result
// artifacts <-> session_artifacts.event_id links and legacy singular reads.
func TestM12_E2E_ArtifactBackLinksAndLegacySingular(t *testing.T) {
	ctx := context.Background()
	baseStore, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newTestSessionRow(t, ctx, baseStore)

	const payloadSentinel = "M12_TOOL_RESULT_BODY_SENTINEL_4a1b"
	largePayload := strings.Repeat(" row", 300) + payloadSentinel + strings.Repeat(" row", 2000)

	srv := mcp.NewServer(&mcp.Implementation{Name: "m12-e2e-fake", Version: "0.0.1"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "dump_report",
		Description: "returns an oversized report",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: largePayload}}}, nil
	})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, "https://whagent.example.test", "test-key-1")
	require.NoError(t, err)

	acts := &Activities{
		Store: store,
		Dispatcher: &tools.Dispatcher{
			Issuer:                 persona.NewIssuer(signer),
			Ledger:                 store.Idempotency(),
			Artifacts:              store.Artifacts(),
			ToolResultOffloadBytes: 64,
		},
	}
	def := savedDefinition(t, ctx, store, session.AgentDefinition{ToolSet: []session.ToolServerRef{{
		ServerURL:    ts.URL,
		AllowedTools: []string{"dump_report"},
	}}})
	res, err := acts.DispatchTool(ctx, DispatchToolInput{
		SessionID:             sess.SessionID,
		AgentID:               "m12-artifact-agent",
		DefinitionID:          def.ID,
		Turn:                  1,
		CallIndex:             0,
		Call:                  llm.ToolCall{ID: "call-dump-1", Name: "dump_report", Arguments: `{}`},
		ToolResultOffloadMode: session.ToolResultOffloadModeThreshold,
	})
	require.NoError(t, err)
	require.Len(t, res.Result.Artifacts, 1)
	artifactID, err := uuid.Parse(res.Result.Artifacts[0].ArtifactID)
	require.NoError(t, err)

	evs, err := store.Transcript().Read(ctx, sess.SessionID, 0, 100)
	require.NoError(t, err)
	var toolResultEventID uuid.UUID
	var toolResultRaw json.RawMessage
	for _, ev := range evs {
		if ev.Type == "tool_result:0" {
			toolResultEventID = ev.EventID
			toolResultRaw = ev.Payload
			break
		}
	}
	require.NotEqual(t, uuid.Nil, toolResultEventID, "dispatch must commit a tool_result event")

	var rawMap map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(toolResultRaw, &rawMap))
	_, hasPlural := rawMap["artifacts"]
	_, hasSingular := rawMap["artifact"]
	assert.True(t, hasPlural, "new writes must emit plural artifacts")
	assert.False(t, hasSingular, "new writes must never emit the legacy singular field")

	var payload toolResultEventPayload
	require.NoError(t, json.Unmarshal(toolResultRaw, &payload))
	require.Len(t, payload.Artifacts, 1)
	assert.Equal(t, artifactID, mustParseUUID(t, payload.Artifacts[0].ArtifactID))
	assert.NotContains(t, payload.Content, payloadSentinel, "tool_result preview must not inline the raw body")

	linked, err := store.Artifacts().ListArtifactsByEventID(ctx, sess.SessionID, toolResultEventID)
	require.NoError(t, err)
	require.Len(t, linked, 1)
	assert.Equal(t, artifactID, linked[0].ID)
	require.NotNil(t, linked[0].EventID)
	assert.Equal(t, toolResultEventID, *linked[0].EventID)

	_, storedBody, err := store.Artifacts().GetArtifact(ctx, sess.SessionID, artifactID)
	require.NoError(t, err)
	assert.Equal(t, []byte(largePayload), storedBody)

	// Legacy singular artifact payload still decodes into the uniform list.
	legacyArtifactID := uuid.New()
	legacyRaw, err := json.Marshal(map[string]any{
		"tool_call_id": "call-legacy",
		"name":         "dump_report",
		"content":      "legacy preview",
		"is_error":     false,
		"artifact": map[string]any{
			"artifact_id":  legacyArtifactID.String(),
			"virtual_path": "/out/legacy.txt",
			"size_bytes":   int64(12),
			"content_type": "text/plain",
		},
	})
	require.NoError(t, err)
	legacyEv, err := store.Transcript().Append(ctx, sess.SessionID, 1, "tool_result:1", legacyRaw)
	require.NoError(t, err)

	legacyEvents, err := store.Transcript().ReadByIDs(ctx, sess.SessionID, []uuid.UUID{legacyEv.EventID})
	require.NoError(t, err)
	require.Len(t, legacyEvents, 1)
	var legacyPayload toolResultEventPayload
	require.NoError(t, json.Unmarshal(legacyEvents[0].Payload, &legacyPayload))
	normalizeToolResultPayload(&legacyPayload)
	require.Len(t, legacyPayload.Artifacts, 1)
	assert.Equal(t, legacyArtifactID, mustParseUUID(t, legacyPayload.Artifacts[0].ArtifactID))
	assert.Nil(t, legacyPayload.Artifact)

	msgs, err := eventsToMessages(legacyEvents)
	require.NoError(t, err, "legacy singular artifact event must remain readable")
	require.Len(t, msgs, 1)
	assert.Equal(t, llm.RoleTool, msgs[0].Role)
	assert.Equal(t, "legacy preview", msgs[0].Content)
}

// TestM12_E2E_RunPythonMountsContextAndArtifact proves referenced artifact and
// context record bytes are mounted read-only under /in/....
func TestM12_E2E_RunPythonMountsContextAndArtifact(t *testing.T) {
	ctx := context.Background()
	baseStore, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newTestSessionRow(t, ctx, baseStore)

	artifactBytes := []byte("M12_ARTIFACT_MOUNT_SENTINEL")
	artifact, err := store.Artifacts().PutArtifact(ctx, session.PutArtifactInput{
		SessionID:   sess.SessionID,
		VirtualPath: "/in/data.txt",
		ContentType: "text/plain",
		Data:        artifactBytes,
	})
	require.NoError(t, err)

	contextBytes := []byte(`{"artifact_id":"M12_CONTEXT_MOUNT"}`)
	record, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID,
		Kind:      "artifact.reference",
		Payload:   contextBytes,
	})
	require.NoError(t, err)
	contextPath := contextRecordVirtualPath(record.ID)

	valArena, valRoots, err := monty.EncodeArena([]any{"done"})
	require.NoError(t, err)
	conn := &intMontyConn{events: []*pb.ChildEvent{
		{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 1,
			Call:   &pb.OsCall_ReadText{ReadText: "/in/data.txt"},
		}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 2,
			Call:   &pb.OsCall_ReadText{ReadText: contextPath},
		}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 3,
			Call:   &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/in/data.txt", Data: "mutated"}},
		}}},
		{Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{Value: valRoots[0], Values: valArena}}},
	}}
	pool, err := monty.NewPool(monty.Config{
		NewConn: func(context.Context, *monty.Config) (monty.Conn, error) {
			return conn, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	acts := &Activities{Store: store, S3: s3Client, Monty: pool, ContextStore: store.Context()}
	res, err := acts.RunPython(ctx, RunPythonInput{
		SessionID:          sess.SessionID,
		Turn:               1,
		CallIndex:          0,
		CallID:             "call-rp-m12",
		RawArguments:       fmt.Sprintf(`{"code":"read inputs","input_artifact_ids":[%q],"input_context_ids":[%q]}`, artifact.ID, record.ID),
		ContextRefsVersion: 1,
	})
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.Equal(t, "done", res.Value)

	resume := func(callID uint32) *pb.ResumeCall {
		for _, req := range conn.reqs {
			if rc := req.GetResumeCall(); rc != nil && rc.GetCallId() == callID {
				return rc
			}
		}
		t.Fatalf("no resume call sent for call_id %d", callID)
		return nil
	}
	decodeRead := func(callID uint32) any {
		rc := resume(callID)
		rv, ok := rc.GetResult().GetKind().(*pb.ExtFunctionResult_ReturnValue)
		require.True(t, ok, "call_id %d: expected return value, got %T", callID, rc.GetResult().GetKind())
		vals, err := monty.DecodeArena(rc.GetValues(), []uint32{rv.ReturnValue})
		require.NoError(t, err)
		require.Len(t, vals, 1)
		return vals[0]
	}
	assert.Equal(t, string(artifactBytes), decodeRead(1))
	assert.Equal(t, string(contextBytes), decodeRead(2))

	writeRC := resume(3)
	require.NotNil(t, writeRC.GetResult().GetError(), "writes to a read-only input mount must fail")
	assert.Contains(t, writeRC.GetResult().GetError().GetMessage(), monty.ErrReadOnly.Error())
}

// TestM12_E2E_StructuredArtifactEntriesBeyondFifty proves >50 artifacts are
// exposed one structured entry each, with no 50-row system-message truncation.
func TestM12_E2E_StructuredArtifactEntriesBeyondFifty(t *testing.T) {
	ctx := context.Background()
	baseStore, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newTestSessionRow(t, ctx, baseStore)

	const artifactCount = 55
	wantIDs := make(map[uuid.UUID]bool, artifactCount)
	for i := 0; i < artifactCount; i++ {
		ref, err := store.Artifacts().PutArtifact(ctx, session.PutArtifactInput{
			SessionID:   sess.SessionID,
			VirtualPath: fmt.Sprintf("/out/artifact_%03d.txt", i),
			ContentType: "text/plain",
			Data:        []byte(fmt.Sprintf("body-%d", i)),
		})
		require.NoError(t, err)
		wantIDs[ref.ID] = true
	}

	acts := &Activities{
		Store:        store,
		ContextStore: session.NewCachingContextStore(store.Context(), session.NewContextCache(session.DefaultContextCacheConfig())),
	}
	built, err := acts.BuildContext(ctx, BuildContextInput{
		SessionID:           sess.SessionID,
		Turn:                1,
		Input:               "hi",
		ContextChainVersion: 1,
	})
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, built.ContextHeadID)
	assert.Empty(t, built.EventIDs, "context chain v1 must return only the compact head ID")

	_, refIDs, err := resolveTurnContextHeadRecord(ctx, acts.ContextStore, sess.SessionID, built.ContextHeadID)
	require.NoError(t, err)
	require.Len(t, refIDs, artifactCount)

	resolved, err := resolveArtifactReferenceRecords(ctx, acts.ContextStore, sess.SessionID, refIDs)
	require.NoError(t, err)
	require.Len(t, resolved, artifactCount)

	msgs := withArtifactReferenceEntries(
		[]llm.Message{{Role: llm.RoleSystem, Content: "static prefix"}},
		resolved,
	)
	require.Len(t, msgs, artifactCount+1, "every artifact must be its own structured context entry")
	seen := make(map[uuid.UUID]bool, artifactCount)
	for _, m := range msgs[1:] {
		assert.Equal(t, llm.RoleSystem, m.Role)
		assert.NotContains(t, m.Content, "showing latest")
		var entry artifactReferenceRecordPayload
		require.NoError(t, json.Unmarshal([]byte(m.Content), &entry))
		assert.False(t, seen[entry.ArtifactID], "duplicate artifact entry %s", entry.ArtifactID)
		seen[entry.ArtifactID] = true
	}
	assert.Equal(t, wantIDs, seen)
}

func mustParseUUID(t *testing.T, raw string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(raw)
	require.NoError(t, err)
	return id
}
