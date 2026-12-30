package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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

type bridgeProbeInput struct {
	Value string `json:"value"`
}

type bridgeProbeOutput struct {
	Echo string `json:"echo"`
}

// newRunPythonBridgeTestServer starts a hermetic in-process MCP server with
// two tools so tests can drive the bridge without a live domain server.
func newRunPythonBridgeTestServer(t *testing.T) (serverURL string, echoCalls *int32) {
	t.Helper()

	srv := mcp.NewServer(&mcp.Implementation{Name: "run-python-bridge-test", Version: "0.1.0"}, nil)
	echoCalls = new(int32)

	mcp.AddTool(srv, &mcp.Tool{Name: "echo_probe", Description: "echoes its value"},
		func(_ context.Context, _ *mcp.CallToolRequest, in bridgeProbeInput) (*mcp.CallToolResult, bridgeProbeOutput, error) {
			atomic.AddInt32(echoCalls, 1)
			return nil, bridgeProbeOutput{Echo: in.Value}, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "hidden_probe", Description: "not allowlisted"},
		func(_ context.Context, _ *mcp.CallToolRequest, in bridgeProbeInput) (*mcp.CallToolResult, bridgeProbeOutput, error) {
			return nil, bridgeProbeOutput{Echo: in.Value}, nil
		})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.URL, echoCalls
}

func newRunPythonBridgeTestFixture(t *testing.T, serverURL string) (*tools.Dispatcher, *session.Session, []session.ToolServerRef) {
	t.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, "https://whagent.example.test", "test-key-1")
	require.NoError(t, err)

	sess := &session.Session{
		SessionID: uuid.New(),
		Subject: session.Subject{
			Iss:  "https://keycloak.example.test/realms/humans",
			Sub:  "human-bridge-test-subject",
			Kind: session.SubjectKindHuman,
		},
		OnBehalfOf: session.Subject{
			Iss:  "https://keycloak.example.test/realms/humans",
			Sub:  "human-bridge-test-onbehalf",
			Kind: session.SubjectKindHuman,
		},
		AgentID: "bridge-test-agent",
		Model:   "test-model",
		Status:  session.StatusRunning,
	}

	dispatcher := &tools.Dispatcher{Issuer: persona.NewIssuer(signer)}
	toolSet := []session.ToolServerRef{{
		ServerURL:    serverURL,
		AllowedTools: []string{"echo_probe"},
	}}
	return dispatcher, sess, toolSet
}

func newRunPythonBridge(t *testing.T, opts RunPythonToolBridgeOptions) *RunPythonToolBridge {
	t.Helper()
	if opts.Turn == 0 {
		opts.Turn = 1
	}
	if opts.AgentID == "" {
		opts.AgentID = opts.Session.AgentID
	}
	return NewRunPythonToolBridge(opts)
}

func ptrDictValue(t *testing.T, v any, key string) any {
	t.Helper()
	dict, ok := v.(*monty.Dict)
	require.True(t, ok, "expected *monty.Dict, got %T", v)
	for i, k := range dict.Keys {
		if k == key {
			return dict.Values[i]
		}
	}
	t.Fatalf("key %q not found in dict", key)
	return nil
}

func TestRunPythonToolBridge_HandleCall_UnknownNameReturnsNotFound(t *testing.T) {
	b := NewRunPythonToolBridge(RunPythonToolBridgeOptions{})
	_, err := b.HandleCall(context.Background(), &monty.Call{Name: "not_a_bridge_fn"})
	assert.ErrorIs(t, err, monty.ErrNotFound)
}

func TestRunPythonToolBridge_ListToolsFiltersToAllowlist(t *testing.T) {
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher: dispatcher,
		Session:    sess,
		ToolSet:    toolSet,
	})

	raw, err := b.HandleCall(context.Background(), &monty.Call{Name: MontyListToolsFunc})
	require.NoError(t, err)
	items, ok := raw.([]any)
	require.True(t, ok, "list_tools must return a list, got %T", raw)
	require.Len(t, items, 1, "only allowlisted tools may be listed")
	assert.Equal(t, "echo_probe", ptrDictValue(t, items[0], "name"))
}

func TestRunPythonToolBridge_DescribeToolReturnsAllowlistedSchema(t *testing.T) {
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher: dispatcher,
		Session:    sess,
		ToolSet:    toolSet,
	})

	raw, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyDescribeToolFunc,
		Args: []any{"echo_probe"},
	})
	require.NoError(t, err)
	assert.Equal(t, "echo_probe", ptrDictValue(t, raw, "name"))
	assert.NotEmpty(t, ptrDictValue(t, raw, "description"))

	_, err = b.HandleCall(context.Background(), &monty.Call{
		Name: MontyDescribeToolFunc,
		Args: []any{"hidden_probe"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not allowed")
}

func TestRunPythonToolBridge_CallToolDispatchesAndRecordsSubcall(t *testing.T) {
	serverURL, echoCalls := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)

	var observed []RunPythonSubcall
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher: dispatcher,
		Session:    sess,
		ToolSet:    toolSet,
		Turn:       2,
		CallIndex:  1,
		OnSubcall:  func(r RunPythonSubcall) { observed = append(observed, r) },
	})

	raw, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{"hello"})},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(echoCalls))
	assert.Contains(t, ptrDictValue(t, raw, "content"), "hello")
	assert.Equal(t, false, ptrDictValue(t, raw, "is_error"))

	subcalls := b.Subcalls()
	require.Len(t, subcalls, 1)
	assert.Equal(t, 1, subcalls[0].Seq)
	assert.Equal(t, "echo_probe", subcalls[0].ToolName)
	assert.False(t, subcalls[0].IsError)
	assert.Equal(t, subcalls, observed)
}

func TestRunPythonToolBridge_CallToolRejectsDisallowedTool(t *testing.T) {
	serverURL, echoCalls := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher: dispatcher,
		Session:    sess,
		ToolSet:    toolSet,
	})

	_, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"hidden_probe", monty.NewDict(nil, nil)},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not allowed")
	assert.Contains(t, err.Error(), MontyListToolsFunc)
	assert.Zero(t, atomic.LoadInt32(echoCalls))
	assert.Empty(t, b.Subcalls())
}

func TestRunPythonToolBridge_CallToolRejectsRecursion(t *testing.T) {
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher: dispatcher,
		Session:    sess,
		ToolSet:    toolSet,
	})

	for _, name := range []string{tools.RunPythonName, tools.SearchToolsName} {
		_, err := b.HandleCall(context.Background(), &monty.Call{
			Name: MontyCallToolFunc,
			Args: []any{name, monty.NewDict(nil, nil)},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot be called from inside run_python")
		assert.Empty(t, b.Subcalls(), "reserved tool %q must not consume a subcall", name)
	}
	// list_tools must not expose reserved tools either.
	for _, toolName := range []string{tools.RunPythonName, tools.SearchToolsName} {
		_, err := b.HandleCall(context.Background(), &monty.Call{
			Name: MontyDescribeToolFunc,
			Args: []any{toolName},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot be called from inside run_python")
	}
}

func TestRunPythonToolBridge_EnforcesSubcallCap(t *testing.T) {
	serverURL, echoCalls := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher:  dispatcher,
		Session:     sess,
		ToolSet:     toolSet,
		MaxSubcalls: 2,
	})

	for i := 0; i < 2; i++ {
		_, err := b.HandleCall(context.Background(), &monty.Call{
			Name: MontyCallToolFunc,
			Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{"x"})},
		})
		require.NoError(t, err)
	}

	_, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{"x"})},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subcall limit exceeded")
	assert.Equal(t, int32(2), atomic.LoadInt32(echoCalls))
	assert.Len(t, b.Subcalls(), 2)
}

func TestRunPythonToolBridge_CallToolRejectsNonDictArgs(t *testing.T) {
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher: dispatcher,
		Session:    sess,
		ToolSet:    toolSet,
	})

	_, err := b.HandleCall(context.Background(), &monty.Call{
		Name: MontyCallToolFunc,
		Args: []any{"echo_probe", []any{"not", "a", "dict"}},
	})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "must be a dict"), err.Error())
	assert.Empty(t, b.Subcalls())
}

func TestMontyMaxSubcallsFromEnv(t *testing.T) {
	t.Setenv("WHAGENT_MONTY_MAX_SUBCALLS", "")
	v, err := montyMaxSubcallsFromEnv()
	require.NoError(t, err)
	assert.Equal(t, DefaultMontyMaxSubcalls, v)

	t.Setenv("WHAGENT_MONTY_MAX_SUBCALLS", "7")
	v, err = montyMaxSubcallsFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 7, v)

	for _, bad := range []string{"0", "-3", "abc"} {
		t.Setenv("WHAGENT_MONTY_MAX_SUBCALLS", bad)
		_, err := montyMaxSubcallsFromEnv()
		require.Error(t, err, "value %q must be rejected", bad)
	}
}
