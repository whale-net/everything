package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

type subcallWriteProbeInput struct {
	Key string `json:"idempotency_key,omitempty"`
}

func (i subcallWriteProbeInput) IdempotencyKey() string { return i.Key }

type subcallWriteProbeOutput struct {
	ReceivedKey string `json:"received_key"`
}

// newSubcallWriteProbeServer exposes a write tool whose schema declares
// idempotency_key and which echoes the key it received, counting invocations
// so replay tests can prove the handler did not run twice.
func newSubcallWriteProbeServer(t *testing.T) (string, *int32) {
	t.Helper()

	calls := new(int32)
	srv := mcp.NewServer(&mcp.Implementation{Name: "subcall-idempotency-test", Version: "0.1.0"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "write_probe", Description: "echoes the idempotency key it received"},
		func(_ context.Context, _ *mcp.CallToolRequest, in subcallWriteProbeInput) (*mcp.CallToolResult, subcallWriteProbeOutput, error) {
			atomic.AddInt32(calls, 1)
			return nil, subcallWriteProbeOutput{ReceivedKey: in.Key}, nil
		})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.URL, calls
}

type subcallCoord struct {
	sessionID uuid.UUID
	turn      int
	callIndex int
}

// subcallCoordLedger models tool_call_idempotency's real unique coordinate
// (session_id, turn, call_index) plus key->outcome storage, so a regression
// that makes subcalls collide with the outer call's coordinate or with a
// top-level tool call is caught at Reserve time.
type subcallCoordLedger struct {
	mu           sync.Mutex
	byCoord      map[subcallCoord]string
	byKey        map[string]*session.ToolCallReservation
	reservations []session.ToolCallReservation
}

func newSubcallCoordLedger() *subcallCoordLedger {
	return &subcallCoordLedger{
		byCoord: make(map[subcallCoord]string),
		byKey:   make(map[string]*session.ToolCallReservation),
	}
}

func (l *subcallCoordLedger) Reserve(_ context.Context, key string, meta session.ToolCallReservation) (session.ToolCallReservation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	coord := subcallCoord{sessionID: meta.SessionID, turn: meta.Turn, callIndex: meta.CallIndex}
	if existingKey, ok := l.byCoord[coord]; ok {
		return *l.byKey[existingKey], nil
	}
	meta.IdempotencyKey = key
	stored := meta
	l.byCoord[coord] = key
	l.byKey[key] = &stored
	l.reservations = append(l.reservations, meta)
	return meta, nil
}

func (l *subcallCoordLedger) RecordOutcome(_ context.Context, key string, outcome json.RawMessage) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	res, ok := l.byKey[key]
	if !ok {
		return fmt.Errorf("record outcome: no reservation for key %q", key)
	}
	res.Outcome = append(json.RawMessage(nil), outcome...)
	return nil
}

func (l *subcallCoordLedger) Lookup(_ context.Context, key string) (*session.ToolCallReservation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	res, ok := l.byKey[key]
	if !ok {
		return nil, nil
	}
	copied := *res
	return &copied, nil
}

func (l *subcallCoordLedger) snapshotReservations() []session.ToolCallReservation {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]session.ToolCallReservation, len(l.reservations))
	copy(out, l.reservations)
	return out
}

func TestDispatch_Subcall_UsesFourCoordinateKeyAndNegativeLedgerCoordinate(t *testing.T) {
	ctx := context.Background()
	serverURL, calls := newSubcallWriteProbeServer(t)
	dispatcher, in := newDispatchTestFixture(t, serverURL)
	ledger := newSubcallCoordLedger()
	dispatcher.Ledger = ledger

	in.Turn = 4
	in.CallIndex = 1
	in.SubcallSeq = 2
	in.Call = llm.ToolCall{ID: "run_python:4:1:2", Name: "write_probe", Arguments: `{}`}

	subcallRes, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	require.False(t, subcallRes.IsError, "unexpected tool error: %s", subcallRes.Content)

	wantSubcallKey := fmt.Sprintf("%s:4:1:2", in.Session.SessionID)
	assert.Contains(t, subcallRes.Content, wantSubcallKey)
	assert.Equal(t, int32(1), atomic.LoadInt32(calls))

	// A top-level call at the same (turn, callIndex) must not collide with
	// the subcall's ledger reservation.
	outer := in
	outer.SubcallSeq = 0
	outer.Call = llm.ToolCall{ID: "call-1", Name: "write_probe", Arguments: `{}`}

	outerRes, err := dispatcher.Dispatch(ctx, outer)
	require.NoError(t, err)
	require.False(t, outerRes.IsError, "unexpected tool error: %s", outerRes.Content)

	wantOuterKey := fmt.Sprintf("%s:4:1", in.Session.SessionID)
	assert.Contains(t, outerRes.Content, wantOuterKey)
	assert.Equal(t, int32(2), atomic.LoadInt32(calls), "the outer call must not replay the subcall's reservation")

	reservations := ledger.snapshotReservations()
	require.Len(t, reservations, 2)

	byKey := make(map[string]session.ToolCallReservation, len(reservations))
	for _, r := range reservations {
		byKey[r.IdempotencyKey] = r
	}
	subRes, ok := byKey[wantSubcallKey]
	require.True(t, ok, "expected a reservation under the 4-coordinate subcall key")
	outerReservation, ok := byKey[wantOuterKey]
	require.True(t, ok, "expected a reservation under the outer 3-coordinate key")

	assert.Less(t, subRes.CallIndex, 0, "subcall reservations must live outside the non-negative top-level index space")
	assert.GreaterOrEqual(t, outerReservation.CallIndex, 0)
	assert.NotEqual(t, outerReservation.CallIndex, subRes.CallIndex)
	assert.Equal(t, 4, subRes.Turn)
}

func TestDispatch_Subcall_RetryReplaysCachedOutcome(t *testing.T) {
	ctx := context.Background()
	serverURL, calls := newSubcallWriteProbeServer(t)
	dispatcher, in := newDispatchTestFixture(t, serverURL)
	ledger := newSubcallCoordLedger()
	dispatcher.Ledger = ledger

	in.Turn = 2
	in.CallIndex = 0
	in.SubcallSeq = 1
	in.Call = llm.ToolCall{ID: "run_python:2:0:1", Name: "write_probe", Arguments: `{}`}

	first, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	require.False(t, first.IsError, "unexpected tool error: %s", first.Content)

	// Simulate a Temporal retry of ActivityRunPython building a fresh
	// Dispatcher over the same ledger and replaying the same subcall.
	retryDispatcher := &tools.Dispatcher{Issuer: dispatcher.Issuer, Ledger: ledger}
	second, err := retryDispatcher.Dispatch(ctx, in)
	require.NoError(t, err)

	assert.Equal(t, first.Content, second.Content, "retry must return the recorded outcome verbatim")
	assert.Equal(t, int32(1), atomic.LoadInt32(calls), "a retried subcall must not re-execute the mutation")
	assert.Len(t, ledger.snapshotReservations(), 1)
}

func TestDispatch_Subcall_DistinctSeqsGetDistinctKeysAndCoordinates(t *testing.T) {
	ctx := context.Background()
	serverURL, calls := newSubcallWriteProbeServer(t)
	dispatcher, in := newDispatchTestFixture(t, serverURL)
	ledger := newSubcallCoordLedger()
	dispatcher.Ledger = ledger

	in.Turn = 1
	in.CallIndex = 3
	in.Call = llm.ToolCall{ID: "run_python:1:3:n", Name: "write_probe", Arguments: `{}`}

	for _, seq := range []int{1, 2} {
		in.SubcallSeq = seq
		res, err := dispatcher.Dispatch(ctx, in)
		require.NoError(t, err)
		require.False(t, res.IsError, "unexpected tool error: %s", res.Content)
		assert.Contains(t, res.Content, fmt.Sprintf("%s:1:3:%d", in.Session.SessionID, seq))
		assert.Equal(t, int32(seq), atomic.LoadInt32(calls))
	}

	reservations := ledger.snapshotReservations()
	require.Len(t, reservations, 2)
	assert.NotEqual(t, reservations[0].IdempotencyKey, reservations[1].IdempotencyKey)
	assert.NotEqual(t, reservations[0].CallIndex, reservations[1].CallIndex)
	assert.Less(t, reservations[0].CallIndex, 0)
	assert.Less(t, reservations[1].CallIndex, 0)
}
