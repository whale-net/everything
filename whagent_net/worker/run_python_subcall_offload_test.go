package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/monty"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

type subcallOffloadArtifactStore struct {
	mu    sync.Mutex
	calls []session.PutArtifactInput
	refs  []session.ArtifactRef
	err   error
}

func (f *subcallOffloadArtifactStore) PutArtifact(_ context.Context, in session.PutArtifactInput) (session.ArtifactRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	if f.err != nil {
		return session.ArtifactRef{}, f.err
	}
	id := in.ID
	if id == uuid.Nil {
		id = uuid.New()
	}
	ref := session.ArtifactRef{
		ID:          id,
		SessionID:   in.SessionID,
		VirtualPath: in.VirtualPath,
		ContentType: in.ContentType,
		SizeBytes:   int64(len(in.Data)),
	}
	f.refs = append(f.refs, ref)
	return ref, nil
}

func (f *subcallOffloadArtifactStore) putCalls() []session.PutArtifactInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]session.PutArtifactInput, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *subcallOffloadArtifactStore) storedRefs() []session.ArtifactRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]session.ArtifactRef, len(f.refs))
	copy(out, f.refs)
	return out
}

func (f *subcallOffloadArtifactStore) GetArtifact(context.Context, uuid.UUID, uuid.UUID) (session.ArtifactRef, []byte, error) {
	return session.ArtifactRef{}, nil, errors.New("not implemented")
}

func (f *subcallOffloadArtifactStore) ListSessionArtifacts(context.Context, uuid.UUID) ([]session.ArtifactRef, error) {
	return nil, errors.New("not implemented")
}

func (f *subcallOffloadArtifactStore) LinkArtifactsToEvent(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID) error {
	return errors.New("not implemented")
}

func (f *subcallOffloadArtifactStore) ListArtifactsByEventID(context.Context, uuid.UUID, uuid.UUID) ([]session.ArtifactRef, error) {
	return nil, errors.New("not implemented")
}

func newSubcallOffloadTextServer(t *testing.T, toolName, body string) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "subcall-offload-test", Version: "0.1.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        toolName,
		Description: "returns a fixed plain-text body",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: body}},
		}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.URL
}

func attachSubcallOffloadVFS(b *RunPythonToolBridge, inputs map[string][]byte) *monty.VirtualFS {
	vfs := monty.NewVirtualFS(monty.VirtualFSOptions{Inputs: inputs, Fallback: b.Host()})
	b.setVFS(vfs)
	return vfs
}

func subcallOffloadDictMap(t *testing.T, v any) map[string]any {
	t.Helper()
	dict, ok := v.(*monty.Dict)
	require.True(t, ok, "expected *monty.Dict, got %T", v)
	out := make(map[string]any, len(dict.Keys))
	for i, k := range dict.Keys {
		key, ok := k.(string)
		require.True(t, ok, "expected string key, got %T", k)
		out[key] = dict.Values[i]
	}
	return out
}

func subcallOffloadReadVFS(t *testing.T, vfs *monty.VirtualFS, path string) string {
	t.Helper()
	raw, err := vfs.Host()(context.Background(), &monty.Call{Name: "read_text", Args: []any{path}})
	require.NoError(t, err)
	s, ok := raw.(string)
	require.True(t, ok, "expected string, got %T", raw)
	return s
}

func TestSubcallOffload_ThresholdMode_OffloadsOversizedJSONResult(t *testing.T) {
	ctx := context.Background()
	bigValue := strings.Repeat("a", 2000)
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)

	art := &subcallOffloadArtifactStore{}
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:   dispatcher,
		Session:      sess,
		ToolSet:      toolSet,
		Turn:         4,
		CallIndex:    2,
		OffloadMode:  session.ToolResultOffloadModeThreshold,
		OffloadBytes: 100,
		Artifacts:    art,
	})
	vfs := attachSubcallOffloadVFS(b, map[string][]byte{"/in/seed.txt": []byte("seed")})

	raw, err := b.HandleCall(ctx, &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{bigValue})},
	})
	require.NoError(t, err)

	calls := art.putCalls()
	require.Len(t, calls, 1)
	stored := calls[0]
	refs := art.storedRefs()
	require.Len(t, refs, 1)
	ref := refs[0]

	assert.Equal(t, sess.SessionID, stored.SessionID)
	assert.Equal(t, "/in/subcalls/1.json", stored.VirtualPath)
	assert.Equal(t, "application/json", stored.ContentType)
	require.True(t, json.Valid(stored.Data))
	assert.Contains(t, string(stored.Data), bigValue)
	assert.Equal(t, int64(len(stored.Data)), ref.SizeBytes)

	m := subcallOffloadDictMap(t, raw)
	assert.Equal(t, ref.ID.String(), m["artifact_id"])
	assert.Equal(t, "/in/subcalls/1.json", m["virtual_path"])
	assert.Equal(t, int64(len(stored.Data)), m["size_bytes"])
	assert.Equal(t, "application/json", m["content_type"])
	assert.Equal(t, false, m["is_error"])

	preview, ok := m["preview"].(string)
	require.True(t, ok, "preview must be a string, got %T", m["preview"])
	assert.Equal(t, preview, m["content"])
	assert.LessOrEqual(t, len(preview), tools.ToolResultPreviewBytes)
	assert.Less(t, len(preview), len(stored.Data))
	assert.Equal(t, string(stored.Data[:len(preview)]), preview)

	assert.Equal(t, string(stored.Data), subcallOffloadReadVFS(t, vfs, "/in/subcalls/1.json"))
	assert.Equal(t, "seed", subcallOffloadReadVFS(t, vfs, "/in/seed.txt"))

	_, err = vfs.Host()(ctx, &monty.Call{Name: "write_text", Args: []any{"/in/subcalls/1.json", "tamper"}})
	assert.ErrorIs(t, err, monty.ErrReadOnly)

	subcalls := b.Subcalls()
	require.Len(t, subcalls, 1)
	assert.Equal(t, 1, subcalls[0].Seq)
	assert.Equal(t, "echo_probe", subcalls[0].ToolName)
	assert.False(t, subcalls[0].IsError)
	assert.Equal(t, ref.ID.String(), subcalls[0].ArtifactID)
}

func TestSubcallOffload_ThresholdMode_SmallResultStaysInline(t *testing.T) {
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)

	art := &subcallOffloadArtifactStore{}
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:   dispatcher,
		Session:      sess,
		ToolSet:      toolSet,
		OffloadMode:  session.ToolResultOffloadModeThreshold,
		OffloadBytes: 100,
		Artifacts:    art,
	})
	vfs := attachSubcallOffloadVFS(b, nil)

	raw, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{"small"})},
	})
	require.NoError(t, err)
	assert.Empty(t, art.putCalls())

	m := subcallOffloadDictMap(t, raw)
	assert.Contains(t, m["content"], "small")
	_, hasArtifactID := m["artifact_id"]
	assert.False(t, hasArtifactID, "inline result must not advertise an artifact")
	_, hasVirtualPath := m["virtual_path"]
	assert.False(t, hasVirtualPath)
	assert.Equal(t, false, m["is_error"])

	subcalls := b.Subcalls()
	require.Len(t, subcalls, 1)
	assert.Empty(t, subcalls[0].ArtifactID)

	exists, err := vfs.Host()(context.Background(), &monty.Call{Name: "exists", Args: []any{"/in/subcalls/1.json"}})
	require.NoError(t, err)
	assert.Equal(t, false, exists)
}

func TestSubcallOffload_AlwaysMode_OffloadsPlainTextResult(t *testing.T) {
	ctx := context.Background()
	const body = "plain text subcall result"
	serverURL := newSubcallOffloadTextServer(t, "subcall_text_probe", body)
	dispatcher, sess, _ := newRunPythonBridgeTestFixture(t, serverURL)
	toolSet := []session.ToolServerRef{{
		ServerURL:    serverURL,
		AllowedTools: []string{"subcall_text_probe"},
	}}

	art := &subcallOffloadArtifactStore{}
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:   dispatcher,
		Session:      sess,
		ToolSet:      toolSet,
		OffloadMode:  session.ToolResultOffloadModeAlways,
		OffloadBytes: 0,
		Artifacts:    art,
	})
	vfs := attachSubcallOffloadVFS(b, nil)

	raw, err := b.HandleCall(ctx, &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"subcall_text_probe", monty.NewDict(nil, nil)},
	})
	require.NoError(t, err)

	calls := art.putCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, "/in/subcalls/1.txt", calls[0].VirtualPath)
	assert.Equal(t, "text/plain; charset=utf-8", calls[0].ContentType)
	assert.Equal(t, []byte(body), calls[0].Data)

	refs := art.storedRefs()
	require.Len(t, refs, 1)
	m := subcallOffloadDictMap(t, raw)
	assert.Equal(t, refs[0].ID.String(), m["artifact_id"])
	assert.Equal(t, "/in/subcalls/1.txt", m["virtual_path"])
	assert.Equal(t, body, m["preview"])
	assert.Equal(t, body, m["content"])
	assert.Equal(t, int64(len(body)), m["size_bytes"])
	assert.Equal(t, "text/plain; charset=utf-8", m["content_type"])
	assert.Equal(t, body, subcallOffloadReadVFS(t, vfs, "/in/subcalls/1.txt"))
}

func TestSubcallOffload_OffMode_KeepsOversizedResultInline(t *testing.T) {
	body := strings.Repeat("z", 1000)
	serverURL := newSubcallOffloadTextServer(t, "subcall_text_probe", body)
	dispatcher, sess, _ := newRunPythonBridgeTestFixture(t, serverURL)
	toolSet := []session.ToolServerRef{{
		ServerURL:    serverURL,
		AllowedTools: []string{"subcall_text_probe"},
	}}

	art := &subcallOffloadArtifactStore{}
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:   dispatcher,
		Session:      sess,
		ToolSet:      toolSet,
		OffloadMode:  session.ToolResultOffloadModeOff,
		OffloadBytes: 10,
		Artifacts:    art,
	})
	vfs := attachSubcallOffloadVFS(b, nil)

	raw, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"subcall_text_probe", monty.NewDict(nil, nil)},
	})
	require.NoError(t, err)
	assert.Empty(t, art.putCalls())

	m := subcallOffloadDictMap(t, raw)
	assert.Equal(t, body, m["content"])
	_, hasArtifactID := m["artifact_id"]
	assert.False(t, hasArtifactID)

	subcalls := b.Subcalls()
	require.Len(t, subcalls, 1)
	assert.Empty(t, subcalls[0].ArtifactID)

	exists, err := vfs.Host()(context.Background(), &monty.Call{Name: "exists", Args: []any{"/in/subcalls/1.txt"}})
	require.NoError(t, err)
	assert.Equal(t, false, exists)
}

func TestSubcallOffload_MultipleSubcallsUseSequentialPaths(t *testing.T) {
	ctx := context.Background()
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)

	art := &subcallOffloadArtifactStore{}
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:   dispatcher,
		Session:      sess,
		ToolSet:      toolSet,
		OffloadMode:  session.ToolResultOffloadModeThreshold,
		OffloadBytes: 50,
		Artifacts:    art,
	})
	vfs := attachSubcallOffloadVFS(b, nil)

	for i := 0; i < 2; i++ {
		_, err := b.HandleCall(ctx, &monty.Call{
			Name: MontyCallToolFunc,
			Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{strings.Repeat("b", 200+i)})},
		})
		require.NoError(t, err)
	}

	calls := art.putCalls()
	require.Len(t, calls, 2)
	assert.Equal(t, "/in/subcalls/1.json", calls[0].VirtualPath)
	assert.Equal(t, "/in/subcalls/2.json", calls[1].VirtualPath)

	refs := art.storedRefs()
	require.Len(t, refs, 2)
	assert.Equal(t, string(calls[0].Data), subcallOffloadReadVFS(t, vfs, "/in/subcalls/1.json"))
	assert.Equal(t, string(calls[1].Data), subcallOffloadReadVFS(t, vfs, "/in/subcalls/2.json"))

	subcalls := b.Subcalls()
	require.Len(t, subcalls, 2)
	assert.Equal(t, 1, subcalls[0].Seq)
	assert.Equal(t, refs[0].ID.String(), subcalls[0].ArtifactID)
	assert.Equal(t, 2, subcalls[1].Seq)
	assert.Equal(t, refs[1].ID.String(), subcalls[1].ArtifactID)
}

func TestSubcallOffload_GracefulDegradationWithoutStore(t *testing.T) {
	bigValue := strings.Repeat("c", 1200)

	t.Run("nil artifact store", func(t *testing.T) {
		serverURL, _ := newRunPythonBridgeTestServer(t)
		dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
		b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
			Dispatcher:  dispatcher,
			Session:     sess,
			ToolSet:     toolSet,
			OffloadMode: session.ToolResultOffloadModeAlways,
			Artifacts:   nil,
		})
		vfs := attachSubcallOffloadVFS(b, nil)

		raw, err := b.HandleCall(context.Background(), &monty.Call{
			Name: MontyCallToolFunc,
			Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{bigValue})},
		})
		require.NoError(t, err)
		m := subcallOffloadDictMap(t, raw)
		_, hasArtifactID := m["artifact_id"]
		assert.False(t, hasArtifactID)
		assert.Contains(t, m["content"], bigValue)

		exists, err := vfs.Host()(context.Background(), &monty.Call{Name: "exists", Args: []any{"/in/subcalls/1.json"}})
		require.NoError(t, err)
		assert.Equal(t, false, exists)
	})

	t.Run("artifact store not configured", func(t *testing.T) {
		serverURL, _ := newRunPythonBridgeTestServer(t)
		dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
		art := &subcallOffloadArtifactStore{err: session.ErrArtifactStoreNotConfigured}
		b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
			Dispatcher:  dispatcher,
			Session:     sess,
			ToolSet:     toolSet,
			OffloadMode: session.ToolResultOffloadModeAlways,
			Artifacts:   art,
		})
		vfs := attachSubcallOffloadVFS(b, nil)

		raw, err := b.HandleCall(context.Background(), &monty.Call{
			Name: MontyCallToolFunc,
			Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{bigValue})},
		})
		require.NoError(t, err)
		assert.Len(t, art.putCalls(), 1)
		m := subcallOffloadDictMap(t, raw)
		_, hasArtifactID := m["artifact_id"]
		assert.False(t, hasArtifactID)
		assert.Contains(t, m["content"], bigValue)

		exists, err := vfs.Host()(context.Background(), &monty.Call{Name: "exists", Args: []any{"/in/subcalls/1.json"}})
		require.NoError(t, err)
		assert.Equal(t, false, exists)
	})
}

func TestSubcallOffload_StoreErrorFailsCallAndRecordsErrorSubcall(t *testing.T) {
	bigValue := strings.Repeat("d", 1200)
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)

	art := &subcallOffloadArtifactStore{err: errors.New("s3 unavailable")}
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:  dispatcher,
		Session:     sess,
		ToolSet:     toolSet,
		OffloadMode: session.ToolResultOffloadModeAlways,
		Artifacts:   art,
	})
	vfs := attachSubcallOffloadVFS(b, nil)

	_, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{bigValue})},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `offload call_tool("echo_probe") result`)
	assert.Contains(t, err.Error(), "s3 unavailable")
	assert.Len(t, art.putCalls(), 1)

	subcalls := b.Subcalls()
	require.Len(t, subcalls, 1)
	assert.True(t, subcalls[0].IsError)
	assert.Empty(t, subcalls[0].ArtifactID)

	exists, err := vfs.Host()(context.Background(), &monty.Call{Name: "exists", Args: []any{"/in/subcalls/1.json"}})
	require.NoError(t, err)
	assert.Equal(t, false, exists)
}

func TestSubcallOffload_MissingActiveVFSErrors(t *testing.T) {
	bigValue := strings.Repeat("e", 1200)
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)

	art := &subcallOffloadArtifactStore{}
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:  dispatcher,
		Session:     sess,
		ToolSet:     toolSet,
		OffloadMode: session.ToolResultOffloadModeAlways,
		Artifacts:   art,
	})

	_, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{bigValue})},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no active virtual filesystem")
	assert.Len(t, art.putCalls(), 1)

	subcalls := b.Subcalls()
	require.Len(t, subcalls, 1)
	assert.True(t, subcalls[0].IsError)
	assert.Empty(t, subcalls[0].ArtifactID)
}

func TestSubcallOffload_ShouldOffloadDecision(t *testing.T) {
	tests := []struct {
		name      string
		mode      session.ToolResultOffloadMode
		bodyLen   int
		threshold int
		want      bool
	}{
		{"off mode ignores oversized body", session.ToolResultOffloadModeOff, 5000, 10, false},
		{"always mode offloads empty result", session.ToolResultOffloadModeAlways, 0, 100, true},
		{"default mode stays inline at exact threshold", "", 100, 100, false},
		{"threshold mode stays inline at exact threshold", session.ToolResultOffloadModeThreshold, 100, 100, false},
		{"threshold mode offloads one byte over", session.ToolResultOffloadModeThreshold, 101, 100, true},
		{"threshold mode disabled when threshold zero", session.ToolResultOffloadModeThreshold, 500, 0, false},
		{"default mode offloads when oversized", "", 500, 100, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, shouldOffloadSubcallResult(tc.mode, tc.bodyLen, tc.threshold))
		})
	}
}

func TestSubcallOffload_BoundedPreviewRespectsUTF8Boundary(t *testing.T) {
	content := strings.Repeat("x", 6) + "😀" + strings.Repeat("y", 20)

	preview := boundedSubcallPreview(content, 8)
	assert.Equal(t, strings.Repeat("x", 6), preview)
	assert.True(t, utf8.ValidString(preview), "preview must not split a UTF-8 rune")

	assert.Equal(t, content, boundedSubcallPreview(content, len(content)))
	assert.Equal(t, content, boundedSubcallPreview(content, 0))
	assert.Equal(t, content, boundedSubcallPreview(content, -1))
}

func TestSubcallOffload_VirtualPathFormat(t *testing.T) {
	assert.Equal(t, "/in/subcalls/3.json", subcallResultVirtualPath(3, ".json"))
	assert.Equal(t, "/in/subcalls/12.txt", subcallResultVirtualPath(12, ".txt"))
}
