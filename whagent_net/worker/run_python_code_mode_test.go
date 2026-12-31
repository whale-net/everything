package main

// Code-mode tests: real Monty worker executing Python that discovers and
// orchestrates a larger MCP tool catalogue through list_tools(),
// describe_tool(name), and call_tool(name, args). These complement the
// scripted-event bridge tests in run_python_tools_test.go by exercising the
// actual sandbox language surface (dict/list access, exception handling,
// pathlib reads) against the real bridge and a live in-process MCP server.
//
// Hermetic: the monty binary is a Bazel data dependency, the MCP server is
// an httptest instance, and the idempotency ledger and artifact store are
// in-memory fakes, so this target needs no Postgres or Docker.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/monty"
	"github.com/whale-net/everything/libs/go/whagent"
	"github.com/whale-net/everything/whagent_net/api/persona"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

const (
	codeModeProbeTools   = 24
	codeModeOffloadLimit = 256
	codeModeSentinel     = "CODE_MODE_OFFLOAD_SENTINEL_9f2b"
)

type codeModeProbeInput struct {
	Value string `json:"value"`
}

type codeModeProbeOutput struct {
	Echo string `json:"echo"`
}

// codeModeMontyBinary resolves the sandbox worker: explicit MONTY_BIN, then
// the Bazel data dependency, then PATH.
func codeModeMontyBinary(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("MONTY_BIN"); p != "" {
		return p
	}
	arch := "amd64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	for _, name := range []string{
		fmt.Sprintf("monty_linux_%s/monty", arch),
		fmt.Sprintf("+_repo_rules2+monty_linux_%s/monty", arch),
	} {
		if p, err := runfiles.Rlocation(name); err == nil {
			if _, statErr := os.Stat(p); statErr == nil {
				return p
			}
		}
	}
	if p, err := exec.LookPath("monty"); err == nil {
		return p
	}
	t.Skip("no monty worker binary: run through Bazel with the monty data dep or set MONTY_BIN")
	return ""
}

// newCodeModeMCPServer serves a larger catalogue: codeModeProbeTools echo
// tools, an oversized JSON tool, an erroring tool, and one hidden from the
// allowlist.
func newCodeModeMCPServer(t *testing.T) (string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "code-mode-test", Version: "0.1.0"}, nil)
	probeCalls := new(atomic.Int32)
	dumpCalls := new(atomic.Int32)

	for i := 0; i < codeModeProbeTools; i++ {
		name := fmt.Sprintf("probe_%02d", i)
		mcp.AddTool(srv, &mcp.Tool{
			Name:        name,
			Description: fmt.Sprintf("Echoes its value back for probe %02d", i),
		}, func(_ context.Context, _ *mcp.CallToolRequest, in codeModeProbeInput) (*mcp.CallToolResult, codeModeProbeOutput, error) {
			probeCalls.Add(1)
			return nil, codeModeProbeOutput{Echo: in.Value}, nil
		})
	}

	payload := `{"report":"` + strings.Repeat("row,1,2,3;", 80) + codeModeSentinel + `"}`
	srv.AddTool(&mcp.Tool{
		Name:        "report_dump",
		Description: "returns an oversized JSON report",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		dumpCalls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: payload}}}, nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        "broken_probe",
		Description: "returns IsError with a message",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "intentional failure"}},
		}, nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        "hidden_probe",
		Description: "exposed by the server but not allowlisted",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "hidden"}}}, nil
	})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.URL, probeCalls, dumpCalls
}

func codeModeAllowlist() []string {
	names := make([]string, 0, codeModeProbeTools+2)
	for i := 0; i < codeModeProbeTools; i++ {
		names = append(names, fmt.Sprintf("probe_%02d", i))
	}
	return append(names, "report_dump", "broken_probe")
}

type codeModeLedger struct {
	mu      sync.Mutex
	byCoord map[string]string
	byKey   map[string]*session.ToolCallReservation
}

func newCodeModeLedger() *codeModeLedger {
	return &codeModeLedger{
		byCoord: make(map[string]string),
		byKey:   make(map[string]*session.ToolCallReservation),
	}
}

func (l *codeModeLedger) Reserve(_ context.Context, key string, meta session.ToolCallReservation) (session.ToolCallReservation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	coord := fmt.Sprintf("%s:%d:%d", meta.SessionID, meta.Turn, meta.CallIndex)
	if existingKey, ok := l.byCoord[coord]; ok {
		return *l.byKey[existingKey], nil
	}
	meta.IdempotencyKey = key
	stored := meta
	l.byCoord[coord] = key
	l.byKey[key] = &stored
	return meta, nil
}

func (l *codeModeLedger) RecordOutcome(_ context.Context, key string, outcome json.RawMessage) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	res, ok := l.byKey[key]
	if !ok {
		return fmt.Errorf("record outcome: no reservation for key %q", key)
	}
	res.Outcome = append(json.RawMessage(nil), outcome...)
	return nil
}

func (l *codeModeLedger) Lookup(_ context.Context, key string) (*session.ToolCallReservation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	res, ok := l.byKey[key]
	if !ok {
		return nil, nil
	}
	copied := *res
	return &copied, nil
}

type codeModeArtifactStore struct {
	mu    sync.Mutex
	blobs map[uuid.UUID][]byte
	refs  []session.ArtifactRef
}

func newCodeModeArtifactStore() *codeModeArtifactStore {
	return &codeModeArtifactStore{blobs: make(map[uuid.UUID][]byte)}
}

func (s *codeModeArtifactStore) PutArtifact(_ context.Context, in session.PutArtifactInput) (session.ArtifactRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := in.ID
	if id == uuid.Nil {
		id = uuid.New()
	}
	sum := sha256.Sum256(in.Data)
	ref := session.ArtifactRef{
		ID:          id,
		SessionID:   in.SessionID,
		VirtualPath: in.VirtualPath,
		ContentType: in.ContentType,
		SizeBytes:   int64(len(in.Data)),
		SHA256:      hex.EncodeToString(sum[:]),
		CreatedAt:   time.Now(),
	}
	s.blobs[id] = append([]byte(nil), in.Data...)
	s.refs = append(s.refs, ref)
	return ref, nil
}

func (s *codeModeArtifactStore) GetArtifact(_ context.Context, sessionID, artifactID uuid.UUID) (session.ArtifactRef, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range s.refs {
		if ref.ID == artifactID && ref.SessionID == sessionID {
			return ref, append([]byte(nil), s.blobs[artifactID]...), nil
		}
	}
	return session.ArtifactRef{}, nil, fmt.Errorf("artifact %s not found", artifactID)
}

func (s *codeModeArtifactStore) ListSessionArtifacts(_ context.Context, sessionID uuid.UUID) ([]session.ArtifactRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []session.ArtifactRef
	for _, ref := range s.refs {
		if ref.SessionID == sessionID {
			out = append(out, ref)
		}
	}
	return out, nil
}

func (s *codeModeArtifactStore) LinkArtifactsToEvent(_ context.Context, _, _ uuid.UUID, _ []uuid.UUID) error {
	return nil
}

func (s *codeModeArtifactStore) ListArtifactsByEventID(_ context.Context, _, _ uuid.UUID) ([]session.ArtifactRef, error) {
	return nil, nil
}

func newCodeModeBridge(t *testing.T, serverURL string, configure func(*RunPythonToolBridgeOptions)) (*RunPythonToolBridge, *session.Session, *codeModeArtifactStore) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, "https://whagent.example.test", "test-key-1")
	require.NoError(t, err)

	sess := &session.Session{
		SessionID: uuid.New(),
		Subject: session.Subject{
			Iss:  "https://keycloak.example.test/realms/humans",
			Sub:  "code-mode-test-subject",
			Kind: session.SubjectKindHuman,
		},
		OnBehalfOf: session.Subject{
			Iss:  "https://keycloak.example.test/realms/humans",
			Sub:  "code-mode-test-onbehalf",
			Kind: session.SubjectKindHuman,
		},
		AgentID: "code-mode-agent",
		Model:   "test-model",
		Status:  session.StatusRunning,
	}
	ledger := newCodeModeLedger()
	artifacts := newCodeModeArtifactStore()
	dispatcher := &tools.Dispatcher{
		Issuer:                 persona.NewIssuer(signer),
		Ledger:                 ledger,
		Artifacts:              artifacts,
		ToolResultOffloadBytes: codeModeOffloadLimit,
	}
	opts := RunPythonToolBridgeOptions{
		Dispatcher:   dispatcher,
		Session:      sess,
		AgentID:      "code-mode-agent",
		ToolSet:      []session.ToolServerRef{{ServerURL: serverURL, AllowedTools: codeModeAllowlist()}},
		Turn:         1,
		CallIndex:    0,
		MaxSubcalls:  50,
		OffloadMode:  session.ToolResultOffloadModeThreshold,
		OffloadBytes: codeModeOffloadLimit,
		Artifacts:    artifacts,
	}
	if configure != nil {
		configure(&opts)
	}
	return NewRunPythonToolBridge(opts), sess, artifacts
}

func runCodeModeSnippet(t *testing.T, binary string, bridge *RunPythonToolBridge, code string) montyExecution {
	t.Helper()
	pool, err := monty.NewPool(monty.Config{
		Binary: binary,
		Limits: monty.Limits{
			MaxMemoryBytes:  128 << 20,
			MaxFeedDuration: 10 * time.Second,
		},
	})
	require.NoError(t, err)
	defer pool.Close()

	execRes, err := executeInMonty(context.Background(), pool, code, nil, bridge)
	require.NoError(t, err)
	return execRes
}

func decodeCodeModeValue(t *testing.T, value string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(value), &out), "returned value must be readable JSON, got %q", value)
	return out
}

// A model can discover many tools, filter them in Python, describe one, and
// batch-call a subset — all inside one run_python call.
func TestCodeMode_ManyToolsDiscoveryAndBatchCalls(t *testing.T) {
	serverURL, probeCalls, _ := newCodeModeMCPServer(t)
	bridge, _, _ := newCodeModeBridge(t, serverURL, nil)

	execRes := runCodeModeSnippet(t, codeModeMontyBinary(t), bridge, `
available = list_tools()
probes = sorted(t["name"] for t in available if t["name"].startswith("probe_"))
schema = describe_tool("probe_07")
param_keys = []
if "parameters" in schema:
    param_keys = sorted(schema["parameters"]["properties"].keys())
error_flags = []
contents = []
for name in probes[:5]:
    out = call_tool(name, {"value": "v-" + name})
    error_flags.append(out["is_error"])
    contents.append(out["content"])
{
    "listed": len(available),
    "probe_count": len(probes),
    "first_probe": probes[0],
    "schema_name": schema["name"],
    "schema_keys": sorted(schema.keys()),
    "param_keys": param_keys,
    "error_flags": error_flags,
    "contents": contents,
}
`)
	require.False(t, execRes.result.IsError, "snippet failed: %s", execRes.result.Error)
	got := decodeCodeModeValue(t, execRes.result.Value)

	assert.Equal(t, float64(codeModeProbeTools+2), got["listed"], "allowlisted catalogue size")
	assert.Equal(t, float64(codeModeProbeTools), got["probe_count"])
	assert.Equal(t, "probe_00", got["first_probe"])
	assert.Equal(t, "probe_07", got["schema_name"])
	assert.Contains(t, got["schema_keys"], "parameters")
	assert.Contains(t, got["param_keys"], "value")
	assert.Equal(t, []any{false, false, false, false, false}, got["error_flags"])

	contents, ok := got["contents"].([]any)
	require.True(t, ok)
	require.Len(t, contents, 5)
	for i, c := range contents {
		assert.Contains(t, c, fmt.Sprintf("v-probe_%02d", i))
	}
	assert.Equal(t, int32(5), probeCalls.Load())
	assert.Len(t, bridge.Subcalls(), 5)
}

// Code-mode snippets need to distinguish a tool that reported IsError from a
// bridge rejection (which raises a catchable Python exception), and keep
// going after each.
func TestCodeMode_ErrorRecoveryAndFiltering(t *testing.T) {
	serverURL, probeCalls, _ := newCodeModeMCPServer(t)
	bridge, _, _ := newCodeModeBridge(t, serverURL, nil)

	execRes := runCodeModeSnippet(t, codeModeMontyBinary(t), bridge, `
caught = ""
try:
    call_tool("hidden_probe", {"value": "x"})
except Exception as exc:
    caught = str(exc)
broken = call_tool("broken_probe", {"value": "x"})
ok = call_tool("probe_00", {"value": "y"})
{
    "caught": caught,
    "broken_error": broken["is_error"],
    "broken_content": broken["content"],
    "ok_error": ok["is_error"],
    "ok_content": ok["content"],
}
`)
	require.False(t, execRes.result.IsError, "snippet failed: %s", execRes.result.Error)
	got := decodeCodeModeValue(t, execRes.result.Value)

	assert.Contains(t, got["caught"], "not allowed")
	assert.Contains(t, got["caught"], "list_tools()")
	assert.Equal(t, true, got["broken_error"])
	assert.Contains(t, got["broken_content"], "intentional failure")
	assert.Equal(t, false, got["ok_error"])
	assert.Contains(t, got["ok_content"], "y")
	assert.Equal(t, int32(1), probeCalls.Load(), "hidden and broken probes must not reach the echo counter")
}

// An oversized call_tool result arrives as a preview plus a /in/subcalls/...
// path; the same snippet reads the full body through pathlib.
func TestCodeMode_OffloadedResultRoundTrip(t *testing.T) {
	serverURL, _, dumpCalls := newCodeModeMCPServer(t)
	bridge, _, artifacts := newCodeModeBridge(t, serverURL, nil)

	execRes := runCodeModeSnippet(t, codeModeMontyBinary(t), bridge, `
import json
from pathlib import Path
out = call_tool("report_dump", {})
text = Path(out["virtual_path"]).read_text()
data = json.loads(text)
{
    "is_error": out["is_error"],
    "virtual_path": out["virtual_path"],
    "preview_bytes": len(out["preview"]),
    "size_bytes": out["size_bytes"],
    "body_bytes": len(text),
    "marker_present": "CODE_MODE_OFFLOAD_SENTINEL_9f2b" in data["report"],
    "preview_has_marker": "CODE_MODE_OFFLOAD_SENTINEL_9f2b" in out["preview"],
}
`)
	require.False(t, execRes.result.IsError, "snippet failed: %s", execRes.result.Error)
	got := decodeCodeModeValue(t, execRes.result.Value)

	assert.Equal(t, false, got["is_error"])
	assert.Equal(t, "/in/subcalls/1.json", got["virtual_path"])
	assert.LessOrEqual(t, got["preview_bytes"], float64(tools.ToolResultPreviewBytes))
	assert.Equal(t, true, got["marker_present"])
	assert.Equal(t, false, got["preview_has_marker"], "preview must stop before the sentinel")
	assert.Equal(t, float64(len(`{"report":"`+strings.Repeat("row,1,2,3;", 80)+codeModeSentinel+`"}`)), got["body_bytes"])
	assert.Equal(t, got["size_bytes"], got["body_bytes"])

	refs, err := artifacts.ListSessionArtifacts(context.Background(), bridge.opts.Session.SessionID)
	require.NoError(t, err)
	require.Len(t, refs, 1)
	assert.Equal(t, "/in/subcalls/1.json", refs[0].VirtualPath)
	assert.Equal(t, int32(1), dumpCalls.Load())
}

// In search mode the sandbox sees only the session's unlocked tools, and
// tools outside that set are rejected inside Python as well.
func TestCodeMode_SearchModeOnlyExposesUnlockedTools(t *testing.T) {
	serverURL, probeCalls, _ := newCodeModeMCPServer(t)
	bridge, _, _ := newCodeModeBridge(t, serverURL, func(opts *RunPythonToolBridgeOptions) {
		opts.Mode = session.ToolLoadingModeSearch
		opts.Unlocked = []string{"probe_03"}
	})

	execRes := runCodeModeSnippet(t, codeModeMontyBinary(t), bridge, `
listed = sorted(t["name"] for t in list_tools())
allowed = call_tool("probe_03", {"value": "yes"})
blocked = ""
try:
    call_tool("probe_07", {"value": "no"})
except Exception as exc:
    blocked = str(exc)
{
    "listed": listed,
    "allowed_content": allowed["content"],
    "blocked": blocked,
}
`)
	require.False(t, execRes.result.IsError, "snippet failed: %s", execRes.result.Error)
	got := decodeCodeModeValue(t, execRes.result.Value)

	assert.Equal(t, []any{"probe_03"}, got["listed"])
	assert.Contains(t, got["allowed_content"], "yes")
	assert.Contains(t, got["blocked"], "not allowed")
	assert.Equal(t, int32(1), probeCalls.Load())
}
