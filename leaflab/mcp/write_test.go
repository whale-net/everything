package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/mcpobs"
)

// knownReadTools are the tools that change nothing. Anything else must be
// registered through AddWriteTool.
var knownReadTools = []string{
	"find_locations", "find_sensors", "reading_summary", "reading_series",
	"list_boards", "get_board", "list_chip_types", "list_sensor_changes", "get_sensor_change",
	"get_sensor_wiring_history", "get_enrolment_code_status",
}

const (
	writeGateToolName = "write_gate_rename"
	writeGateRPC      = apiMethodPrefix + "RenameBoard"
)

type writeGateTokenKey struct{}

// writeGateBoard stands in for the state behind leaflab-api and records the
// token each call would carry.
type writeGateBoard struct {
	mu     sync.Mutex
	name   string
	tokens []string
}

type writeGateInput struct {
	Name string `json:"name"`
}

type writeGateOutput struct {
	Name string `json:"name"`
}

// newWriteGateSession serves the read tools plus one write tool behind the real
// auth middleware, for a caller presenting rawToken.
func newWriteGateSession(t *testing.T, caller CallerIdentity, rawToken string, exchanger TokenExchanger, board *writeGateBoard) *mcp.ClientSession {
	t.Helper()
	orig := withUserToken
	withUserToken = func(ctx context.Context, token string) context.Context {
		return context.WithValue(ctx, writeGateTokenKey{}, token)
	}
	t.Cleanup(func() { withUserToken = orig })

	srv := mcp.NewServer(Implementation, nil)
	registerTools(srv, &fakeLeafLabClient{})
	AddWriteTool(srv, &mcp.Tool{Name: writeGateToolName},
		func(ctx context.Context, _ *mcp.CallToolRequest, in writeGateInput) (*mcp.CallToolResult, writeGateOutput, error) {
			token, _ := ctx.Value(writeGateTokenKey{}).(string)
			board.mu.Lock()
			defer board.mu.Unlock()
			board.name = in.Name
			board.tokens = append(board.tokens, token)
			return nil, writeGateOutput{Name: board.name}, nil
		}, writeGateRPC)

	handler := AuthMiddlewareWithOptions(&fakeTokenVerifier{caller: caller}, nil,
		AuthOptions{Exchanger: exchanger}, mcpobs.NewStreamableHandler(srv))
	return connectWriteGate(t, handler, rawToken)
}

func connectWriteGate(t *testing.T, handler http.Handler, rawToken string) *mcp.ClientSession {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "write-gate-test", Version: "0.1.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   ts.URL,
		HTTPClient: &http.Client{Transport: bearerRoundTripper{token: rawToken, base: http.DefaultTransport}},
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

type writeGateExchanger struct{}

func (writeGateExchanger) Exchange(context.Context, string) (string, *grpcauth.Claims, error) {
	return "grant-jwt", nil, nil
}

func callWriteGate(t *testing.T, session *mcp.ClientSession) *mcp.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      writeGateToolName,
		Arguments: map[string]any{"name": "changed"},
	})
	require.NoError(t, err)
	return res
}

func TestAddWriteTool_RefusesWithoutChangeAccess(t *testing.T) {
	cases := map[string]CallerIdentity{
		"read-only credential":                {Identity: "owner-sub", Origin: apitoken.OriginSignIn},
		"admin without change access":         {Identity: "admin-sub", Origin: apitoken.OriginSignIn},
		"origin that can never change things": {Identity: "owner-sub", Origin: apitoken.OriginNamed, HasChangeAccess: true},
	}
	for name, caller := range cases {
		t.Run(name, func(t *testing.T) {
			board := &writeGateBoard{name: "original"}
			session := newWriteGateSession(t, caller, "ll_opaque", writeGateExchanger{}, board)

			res := callWriteGate(t, session)

			assert.True(t, res.IsError)
			require.Len(t, res.Content, 1)
			assert.Equal(t, noChangeAccessMsg, res.Content[0].(*mcp.TextContent).Text)
			assert.Equal(t, "original", board.name)
			assert.Empty(t, board.tokens, "a refused write must not reach leaflab-api")
		})
	}
}

func TestAddWriteTool_ForwardsOpaqueCredential(t *testing.T) {
	board := &writeGateBoard{name: "original"}
	caller := CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn, HasChangeAccess: true}
	session := newWriteGateSession(t, caller, "ll_opaque", writeGateExchanger{}, board)

	res := callWriteGate(t, session)

	assert.False(t, res.IsError)
	assert.Equal(t, "changed", board.name)
	assert.Equal(t, []string{"ll_opaque"}, board.tokens, "writes carry the credential, not the grant token")
}

func TestAddWriteTool_UnknownToolErrors(t *testing.T) {
	board := &writeGateBoard{name: "original"}
	caller := CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn, HasChangeAccess: true}
	session := newWriteGateSession(t, caller, "ll_opaque", nil, board)

	_, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "reassign_board_owner",
		Arguments: map[string]any{"name": "changed"},
	})

	assert.ErrorContains(t, err, "unknown tool")
	assert.Equal(t, "original", board.name)
}

// Every tool the production handler lists is a known read tool or a gated
// write limited to configuration RPCs.
func TestToolRegistry_OnlyConfigurationWrites(t *testing.T) {
	handler, err := NewMCPHandler(Config{}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn}})
	require.NoError(t, err)
	session := connectWriteGate(t, handler, "ll_opaque")

	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	require.Empty(t, listed.NextCursor, "every tool must be checked")
	require.NotEmpty(t, listed.Tools)

	for _, tool := range listed.Tools {
		rpcs, isWrite := tool.Meta[writeRPCsMetaKey].([]any)
		if !isWrite {
			assert.Contains(t, knownReadTools, tool.Name, "%s is neither a known read tool nor registered with AddWriteTool", tool.Name)
			continue
		}
		assert.NotContains(t, knownReadTools, tool.Name)
		assert.NotEmpty(t, rpcs, tool.Name)
		for _, rpc := range rpcs {
			name, _ := rpc.(string)
			assert.True(t, ConfigurationRPCs[name], "%s offers %v", tool.Name, rpc)
		}
	}
}

func TestConfigurationRPCs(t *testing.T) {
	var got []string
	for rpc, allowed := range ConfigurationRPCs {
		assert.True(t, allowed, rpc)
		assert.True(t, apitoken.CredentialWrites[rpc], "%s is not callable by a credential", rpc)
		assert.NotContains(t, apitoken.CredentialDenied, rpc)
		got = append(got, rpc)
	}

	var want []string
	for _, name := range []string{
		"PushDeviceConfig", "RenameBoard", "SetBoardRegion", "RenameSensor", "PlaceSensor",
		"CreateRegion", "RenameRegion", "ReparentRegion",
		"AddSensorChip", "RewireChip", "CreateEnrolmentCode", "CreateRepairCode",
	} {
		want = append(want, apiMethodPrefix+name)
	}
	assert.ElementsMatch(t, want, got)
}

func TestAddWriteTool_PanicsOutsideConfiguration(t *testing.T) {
	cases := map[string][]string{
		"no RPC":                      nil,
		"owner reassignment":          {apiMethodPrefix + "ReassignBoardOwner"},
		"owner clearing":              {apiMethodPrefix + "ClearBoardOwner"},
		"firmware import":             {apiMethodPrefix + "ImportFirmwareRelease"},
		"firmware withdraw":           {apiMethodPrefix + "WithdrawFirmwareRelease"},
		"firmware approve":            {apiMethodPrefix + "ApproveRelease"},
		"firmware dev offer":          {apiMethodPrefix + "QueueDevOffer"},
		"firmware dev upload":         {apiMethodPrefix + "RequestDevUpload"},
		"allowed mixed with outsider": {writeGateRPC, apiMethodPrefix + "ApproveRelease"},
	}
	handler := func(context.Context, *mcp.CallToolRequest, writeGateInput) (*mcp.CallToolResult, writeGateOutput, error) {
		return nil, writeGateOutput{}, nil
	}
	for name, rpcs := range cases {
		t.Run(name, func(t *testing.T) {
			srv := mcp.NewServer(Implementation, nil)
			assert.Panics(t, func() {
				AddWriteTool(srv, &mcp.Tool{Name: writeGateToolName}, handler, rpcs...)
			})
		})
	}
}
