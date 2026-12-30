package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

type fakeArtifactStore struct {
	calls []session.PutArtifactInput
	err   error
}

func (f *fakeArtifactStore) PutArtifact(_ context.Context, in session.PutArtifactInput) (session.ArtifactRef, error) {
	f.calls = append(f.calls, in)
	if f.err != nil {
		return session.ArtifactRef{}, f.err
	}
	id := in.ID
	if id == uuid.Nil {
		id = uuid.New()
	}
	return session.ArtifactRef{
		ID:          id,
		SessionID:   in.SessionID,
		VirtualPath: in.VirtualPath,
		S3Bucket:    "test-bucket",
		S3Key:       session.ArtifactObjectKey(in.SessionID, id),
		ContentType: in.ContentType,
		SizeBytes:   int64(len(in.Data)),
	}, nil
}

func (f *fakeArtifactStore) GetArtifact(_ context.Context, _, _ uuid.UUID) (session.ArtifactRef, []byte, error) {
	return session.ArtifactRef{}, nil, errors.New("not implemented")
}

func (f *fakeArtifactStore) ListSessionArtifacts(_ context.Context, _ uuid.UUID) ([]session.ArtifactRef, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeArtifactStore) LinkArtifactsToEvent(_ context.Context, _, _ uuid.UUID, _ []uuid.UUID) error {
	return errors.New("not implemented")
}

func (f *fakeArtifactStore) ListArtifactsByEventID(_ context.Context, _, _ uuid.UUID) ([]session.ArtifactRef, error) {
	return nil, errors.New("not implemented")
}

type fakeLedger struct {
	outcomes map[string]json.RawMessage
}

func (l *fakeLedger) Reserve(_ context.Context, key string, meta session.ToolCallReservation) (session.ToolCallReservation, error) {
	meta.IdempotencyKey = key
	if existing, ok := l.outcomes[key]; ok {
		meta.Outcome = existing
	}
	return meta, nil
}

func (l *fakeLedger) RecordOutcome(_ context.Context, key string, outcome json.RawMessage) error {
	if l.outcomes == nil {
		l.outcomes = make(map[string]json.RawMessage)
	}
	l.outcomes[key] = outcome
	return nil
}

func (l *fakeLedger) Lookup(_ context.Context, key string) (*session.ToolCallReservation, error) {
	if outcome, ok := l.outcomes[key]; ok {
		return &session.ToolCallReservation{IdempotencyKey: key, Outcome: outcome}, nil
	}
	return nil, nil
}

func newTextPayloadServer(t *testing.T, toolName, body string) string {
	t.Helper()

	srv := mcp.NewServer(&mcp.Implementation{Name: "offload-test-server", Version: "0.1.0"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: toolName, Description: "returns fixed text body"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ readProbeInput) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: body}},
			}, nil, nil
		})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestDispatch_Offload_Threshold_SmallUnchanged(t *testing.T) {
	ctx := context.Background()
	body := `{"channel_id":"small"}`
	serverURL := newTextPayloadServer(t, "read_probe", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	art := &fakeArtifactStore{}
	dispatcher.Artifacts = art
	dispatcher.ToolResultOffloadBytes = len(body) // exact boundary must stay inline

	in.Turn = 1
	in.CallIndex = 0
	in.Call = llm.ToolCall{ID: "call-1", Name: "read_probe", Arguments: `{"channel_id":"small"}`}

	res, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	assert.Empty(t, art.calls)
	assert.Nil(t, res.Artifact)
	assert.Empty(t, res.Artifacts)
	assert.Equal(t, body, res.Content)
}

func TestDispatch_Offload_Threshold_OversizedJSON(t *testing.T) {
	ctx := context.Background()
	body := `{"data":"` + strings.Repeat("a", tools.ToolResultPreviewBytes+200) + `"}`
	serverURL := newTextPayloadServer(t, "read/probe tool", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	art := &fakeArtifactStore{}
	ledger := &fakeLedger{}
	dispatcher.Artifacts = art
	dispatcher.Ledger = ledger
	dispatcher.ToolResultOffloadBytes = 100

	in.Turn = 3
	in.CallIndex = 2
	in.Call = llm.ToolCall{ID: "call-2", Name: "read/probe tool", Arguments: `{"channel_id":"c1"}`}

	res, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	require.Len(t, art.calls, 1)

	stored := art.calls[0]
	assert.Equal(t, in.Session.SessionID, stored.SessionID)
	assert.Equal(t, "/in/tool_results/t3_c2_read_probe_tool.json", stored.VirtualPath)
	assert.Equal(t, "application/json", stored.ContentType)
	assert.Equal(t, []byte(body), stored.Data)

	assert.Nil(t, res.Artifact)
	require.Len(t, res.Artifacts, 1)
	assert.Equal(t, stored.VirtualPath, res.Artifacts[0].VirtualPath)
	assert.Equal(t, int64(len(body)), res.Artifacts[0].SizeBytes)
	assert.Equal(t, "application/json", res.Artifacts[0].ContentType)
	assert.NotEmpty(t, res.Artifacts[0].ArtifactID)

	assert.Contains(t, res.Content, "[tool result offloaded to artifact]")
	assert.Contains(t, res.Content, "artifact_id: "+res.Artifacts[0].ArtifactID)
	assert.Contains(t, res.Content, "virtual_path: "+res.Artifacts[0].VirtualPath)
	assert.Contains(t, res.Content, "content_type: application/json")
	assert.NotContains(t, res.Content, body)
	assert.Less(t, len(res.Content), len(body))

	// Ledger outcome must store the offloaded result, not the raw oversized body.
	require.Len(t, ledger.outcomes, 1)
	for _, raw := range ledger.outcomes {
		var saved tools.Result
		require.NoError(t, json.Unmarshal(raw, &saved))
		assert.Nil(t, saved.Artifact)
		require.Len(t, saved.Artifacts, 1)
		assert.Equal(t, res.Artifacts[0].ArtifactID, saved.Artifacts[0].ArtifactID)
		assert.NotContains(t, saved.Content, body)
	}
}

func TestDispatch_Offload_PlainTextAndUTF8Preview(t *testing.T) {
	ctx := context.Background()
	// Place a 4-byte rune straddling the ToolResultPreviewBytes boundary.
	body := strings.Repeat("x", tools.ToolResultPreviewBytes-2) + "😀" + strings.Repeat("y", 50)
	serverURL := newTextPayloadServer(t, "read_probe", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	art := &fakeArtifactStore{}
	dispatcher.Artifacts = art
	dispatcher.ToolResultOffloadBytes = 10

	in.Turn = 1
	in.CallIndex = 0
	in.Call = llm.ToolCall{ID: "call-1", Name: "read_probe", Arguments: `{"channel_id":"c1"}`}

	res, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	require.Len(t, art.calls, 1)
	assert.Equal(t, "/in/tool_results/t1_c0_read_probe.txt", art.calls[0].VirtualPath)
	assert.Equal(t, "text/plain; charset=utf-8", art.calls[0].ContentType)
	assert.True(t, utf8.ValidString(res.Content), "preview must not split a UTF-8 rune")
	assert.NotContains(t, res.Content, "😀")
}

func TestDispatch_Offload_AlwaysMode_OffloadsSmallResultWithZeroThreshold(t *testing.T) {
	ctx := context.Background()
	body := "ok"
	serverURL := newTextPayloadServer(t, "read_probe", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	art := &fakeArtifactStore{}
	dispatcher.Artifacts = art
	dispatcher.ToolResultOffloadBytes = 0 // threshold disabled

	in.ToolResultOffloadMode = session.ToolResultOffloadModeAlways
	in.Turn = 2
	in.CallIndex = 1
	in.Call = llm.ToolCall{ID: "call-1", Name: "read_probe", Arguments: `{"channel_id":"c1"}`}

	res, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	require.Len(t, art.calls, 1)
	assert.Nil(t, res.Artifact)
	require.Len(t, res.Artifacts, 1)
	assert.Equal(t, int64(len(body)), res.Artifacts[0].SizeBytes)
	assert.Contains(t, res.Content, "artifact_id: "+res.Artifacts[0].ArtifactID)
}

func TestDispatch_Offload_OffMode_KeepsOversizedInline(t *testing.T) {
	ctx := context.Background()
	body := strings.Repeat("z", 1000)
	serverURL := newTextPayloadServer(t, "read_probe", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	art := &fakeArtifactStore{}
	dispatcher.Artifacts = art
	dispatcher.ToolResultOffloadBytes = 10

	in.ToolResultOffloadMode = session.ToolResultOffloadModeOff
	in.Turn = 1
	in.CallIndex = 0
	in.Call = llm.ToolCall{ID: "call-1", Name: "read_probe", Arguments: `{"channel_id":"c1"}`}

	res, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	assert.Empty(t, art.calls)
	assert.Nil(t, res.Artifact)
	assert.Empty(t, res.Artifacts)
	assert.Equal(t, body, res.Content)
}

func TestDispatch_Offload_GracefulDegradation_NilStore(t *testing.T) {
	ctx := context.Background()
	body := strings.Repeat("z", 500)
	serverURL := newTextPayloadServer(t, "read_probe", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	dispatcher.Artifacts = nil
	dispatcher.ToolResultOffloadBytes = 10

	in.ToolResultOffloadMode = session.ToolResultOffloadModeAlways
	in.Turn = 1
	in.CallIndex = 0
	in.Call = llm.ToolCall{ID: "call-1", Name: "read_probe", Arguments: `{"channel_id":"c1"}`}

	res, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	assert.Nil(t, res.Artifact)
	assert.Equal(t, body, res.Content)
}

func TestDispatch_Offload_GracefulDegradation_StoreNotConfiguredErr(t *testing.T) {
	ctx := context.Background()
	body := strings.Repeat("z", 500)
	serverURL := newTextPayloadServer(t, "read_probe", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	dispatcher.Artifacts = &fakeArtifactStore{err: session.ErrArtifactStoreNotConfigured}
	dispatcher.ToolResultOffloadBytes = 10

	in.Turn = 1
	in.CallIndex = 0
	in.Call = llm.ToolCall{ID: "call-1", Name: "read_probe", Arguments: `{"channel_id":"c1"}`}

	res, err := dispatcher.Dispatch(ctx, in)
	require.NoError(t, err)
	assert.Nil(t, res.Artifact)
	assert.Equal(t, body, res.Content)
}

func TestDispatch_Offload_StoreErrorPropagates(t *testing.T) {
	ctx := context.Background()
	body := strings.Repeat("z", 500)
	serverURL := newTextPayloadServer(t, "read_probe", body)
	dispatcher, in := newDispatchTestFixture(t, serverURL)

	dispatcher.Artifacts = &fakeArtifactStore{err: errors.New("s3 unavailable")}
	dispatcher.ToolResultOffloadBytes = 10

	in.Turn = 1
	in.CallIndex = 0
	in.Call = llm.ToolCall{ID: "call-1", Name: "read_probe", Arguments: `{"channel_id":"c1"}`}

	_, err := dispatcher.Dispatch(ctx, in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "offload tool result")
	assert.Contains(t, err.Error(), "s3 unavailable")
}
