package main

// Shared-content caller matrix for every agent tool: each tool is called as
// the owner, an active friend, a former grantee and an unrelated user through
// a share-aware API stand-in, and the tool's declared shared rule drives the
// assertion. A tool with no declared rule or no matrix entry fails the build.

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/callermatrix"
)

type sharedMatrixCaller struct {
	name         string
	owner        string
	identity     string
	raw          string
	origin       string
	changeAccess bool
}

func sharedMatrixCallers() map[callermatrix.CallerKind][]sharedMatrixCaller {
	return map[callermatrix.CallerKind][]sharedMatrixCaller{
		callermatrix.Owner: {
			{name: "owner credential", owner: "alice", identity: "alice-sub", raw: "ll_alice", origin: apitoken.OriginSignIn, changeAccess: true},
			{name: "owner notebook", owner: "alice", identity: "alice-sub", raw: "ll_alice_nb", origin: apitoken.OriginNamed},
		},
		callermatrix.Friend: {
			{name: "friend sign-in", owner: "friend", identity: "carol-sub", raw: "ll_carol", origin: apitoken.OriginSignIn, changeAccess: true},
			{name: "friend API token", owner: "friend", identity: "carol-sub", raw: "ll_carol_token", origin: apitoken.OriginTokensPage},
			{name: "friend notebook", owner: "friend", identity: "carol-sub", raw: "ll_carol_nb", origin: apitoken.OriginNamed},
			{name: "friend agent grant", owner: "friend", identity: "carol-sub", raw: "ll_carol_grant", origin: apitoken.OriginSignIn},
		},
		callermatrix.FormerGrantee: {
			{name: "former sign-in", owner: "former", identity: "dave-sub", raw: "ll_dave", origin: apitoken.OriginSignIn, changeAccess: true},
			{name: "former API token", owner: "former", identity: "dave-sub", raw: "ll_dave_token", origin: apitoken.OriginTokensPage},
			{name: "former notebook", owner: "former", identity: "dave-sub", raw: "ll_dave_nb", origin: apitoken.OriginNamed},
		},
		callermatrix.Unrelated: {
			{name: "unrelated sign-in", owner: "erin", identity: "erin-sub", raw: "ll_erin", origin: apitoken.OriginSignIn, changeAccess: true},
			{name: "unrelated API token", owner: "erin", identity: "erin-sub", raw: "ll_erin_token", origin: apitoken.OriginTokensPage},
		},
	}
}

func sharedMatrixOwnerByToken() map[string]string {
	out := map[string]string{
		// Read tools forward the exchanged grant token; writes forward the raw credential.
		"grant-alice-sub": "alice",
		"grant-carol-sub": "friend",
		"grant-dave-sub":  "former",
		"grant-erin-sub":  "unrelated",
	}
	for _, callers := range sharedMatrixCallers() {
		for _, c := range callers {
			out[c.raw] = c.owner
		}
	}
	return out
}

// sharedMatrixConn stands in for leaflab-api with an open friend share on
// alice's board: alice owns, friend sees the shared board view-only, former
// and unrelated see nothing. Remaining fields match accessInventoryConn.
type sharedMatrixConn struct {
	grpc.ClientConnInterface
	mu           sync.Mutex
	calls        []toolRPCCall
	resp         proto.Message
	rule         toolSharedRule
	ownerByToken map[string]string
	supportMDs   []string
}

func sharedMatrixTouchesAlice(req proto.Message) bool {
	return accessInventoryTouchesAlice(req.ProtoReflect())
}

func sharedMatrixRequestsIncludeShared(req proto.Message) bool {
	switch r := req.(type) {
	case *leaflabapipb.ListBoardsWithStateRequest:
		return r.GetIncludeShared()
	case *leaflabapipb.ListSensorsRequest:
		return r.GetIncludeShared()
	case *leaflabapipb.QueryReadingsRequest:
		return r.GetIncludeShared()
	case *leaflabapipb.GetRegionTreeRequest:
		return r.GetIncludeShared()
	}
	return false
}

func markSharedLeftOut(reply proto.Message) {
	m := reply.ProtoReflect()
	fd := m.Descriptor().Fields().ByName("shared_left_out")
	if fd != nil && fd.Kind() == protoreflect.BoolKind {
		m.Set(fd, protoreflect.ValueOfBool(true))
	}
}

func (c *sharedMatrixConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	token, _ := ctx.Value(writeGateTokenKey{}).(string)
	req := args.(proto.Message)
	c.calls = append(c.calls, toolRPCCall{method: method, req: proto.Clone(req), token: token})
	if md, ok := metadata.FromOutgoingContext(ctx); ok {
		c.supportMDs = append(c.supportMDs, md.Get("x-leaflab-support-access")...)
	}
	owner, known := c.ownerByToken[token]
	if !known {
		return status.Error(codes.Unauthenticated, "unknown credential")
	}
	out := reply.(proto.Message)
	if c.rule == toolSharedPublic {
		if c.resp != nil {
			proto.Merge(out, c.resp)
		}
		return nil
	}
	touches := sharedMatrixTouchesAlice(req)
	switch owner {
	case "alice":
		if c.resp != nil {
			proto.Merge(out, c.resp)
		}
		return nil
	case "friend":
		switch c.rule {
		case toolSharedOwnerWrite:
			return status.Error(codes.PermissionDenied, "caller does not own this board")
		case toolSharedOwnerOnly:
			if touches {
				return status.Error(codes.NotFound, "item not found")
			}
			return nil
		case toolSharedCallerOwn:
			if touches {
				return status.Error(codes.NotFound, "region not found")
			}
			return nil
		case toolSharedShares:
			proto.Merge(out, &leaflabapipb.ListSharesResponse{SharedWithMe: []*leaflabapipb.SharedWithMeShare{{
				BoardShareId: 11, BoardId: 3, BoardName: "porch", OwnerDisplayName: "Alice", ViewOnly: true,
			}}})
			return nil
		case toolSharedNamedRead:
			if !touches {
				return nil
			}
			if c.resp != nil {
				proto.Merge(out, c.resp)
			}
			return nil
		case toolSharedOptInRead:
			if sharedMatrixRequestsIncludeShared(req) {
				if c.resp != nil {
					proto.Merge(out, c.resp)
				}
				return nil
			}
			markSharedLeftOut(out)
			return nil
		}
		return nil
	default: // former grantee, unrelated
		if touches {
			return status.Error(codes.NotFound, "item not found")
		}
		return nil
	}
}

func newSharedMatrixSession(t *testing.T, conn *sharedMatrixConn, caller sharedMatrixCaller) *mcp.ClientSession {
	t.Helper()
	orig := withUserToken
	withUserToken = func(ctx context.Context, token string) context.Context {
		return context.WithValue(ctx, writeGateTokenKey{}, token)
	}
	t.Cleanup(func() { withUserToken = orig })

	handler, err := NewMCPHandlerWithOptions(Config{}, leaflabapipb.NewLeafLabAPIClient(conn),
		&fakeTokenVerifier{caller: CallerIdentity{Identity: caller.identity, Origin: caller.origin, HasChangeAccess: caller.changeAccess}},
		accessInventorySubjectExchanger{})
	require.NoError(t, err)
	return connectWriteGate(t, handler, caller.raw)
}

func sharedMatrixWithIncludeShared(t *testing.T, args string) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(args), &m))
	m["include_shared"] = true
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return string(b)
}

func sharedMatrixLeaksAlice(text string) bool {
	for _, marker := range accessInventoryAliceNames {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// TestAccessInventory_SharedCallerMatrix runs every registered tool for every
// caller kind and credential transport and checks its declared shared rule.
func TestAccessInventory_SharedCallerMatrix(t *testing.T) {
	fixtures := accessInventoryFixtures()
	ownerByToken := sharedMatrixOwnerByToken()
	transports := sharedMatrixCallers()

	for _, name := range slices.Sorted(maps.Keys(toolAccessRules)) {
		rule := toolAccessRules[name]
		fx, ok := fixtures[name]
		if !ok {
			t.Errorf("tool %s has no shared-content caller-matrix fixture", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			for _, kind := range callermatrix.Callers() {
				for _, caller := range transports[kind] {
					t.Run(string(kind)+"/"+caller.name, func(t *testing.T) {
						conn := &sharedMatrixConn{resp: fx.resp, rule: rule.shared, ownerByToken: ownerByToken}
						session := newSharedMatrixSession(t, conn, caller)
						res, text := toolRPCCallTool(t, session, name, fx.args)
						if rule.kind == accessInventoryWrite && !caller.changeAccess {
							assert.Truef(t, res.IsError, "%s/%s write without change access must be refused: %s", kind, caller.name, text)
							assert.Equal(t, noChangeAccessMsg, text)
							assert.Empty(t, conn.calls, "a refused write must not reach leaflab-api")
							return
						}
						sharedMatrixAssert(t, name, rule, kind, caller.name, res, text, conn, fx)
					})
				}
			}
			// include_shared brings the shared content in for each recipient
			// transport while former, unrelated and owner-only rules do not.
			if rule.shared == toolSharedOptInRead {
				withShared := sharedMatrixWithIncludeShared(t, fx.args)
				for _, kind := range callermatrix.Callers() {
					for _, caller := range transports[kind] {
						t.Run("include_shared/"+string(kind)+"/"+caller.name, func(t *testing.T) {
							conn := &sharedMatrixConn{resp: fx.resp, rule: rule.shared, ownerByToken: ownerByToken}
							session := newSharedMatrixSession(t, conn, caller)
							res, text := toolRPCCallTool(t, session, name, withShared)
							switch kind {
							case callermatrix.Owner:
								require.False(t, res.IsError, text)
								if fx.resp != nil {
									sharedMatrixHasAlice(t, text)
								}
							case callermatrix.Friend:
								require.False(t, res.IsError, text)
								if fx.resp != nil {
									sharedMatrixHasAlice(t, text)
								}
							default:
								if !res.IsError {
									assert.False(t, sharedMatrixLeaksAlice(text), "former/unrelated sees shared data: %q", text)
								}
							}
						})
					}
				}
			}
		})
	}
}

func sharedMatrixHasAlice(t *testing.T, text string) {
	t.Helper()
	if !sharedMatrixLeaksAlice(text) {
		t.Fatalf("shared response carries no owner data: %q", text)
	}
}

func sharedMatrixAssert(t *testing.T, name string, rule toolAccessRule, kind callermatrix.CallerKind, transport string, res *mcp.CallToolResult, text string, conn *sharedMatrixConn, fx accessInventoryFixture) {
	t.Helper()
	who := string(kind) + "/" + transport
	switch rule.shared {
	case toolSharedLocal:
		assert.Emptyf(t, conn.calls, "%s: built-in tool must not call leaflab-api", who)
		require.Falsef(t, res.IsError, "%s: %s", who, text)
		return
	case toolSharedPublic:
		require.Falsef(t, res.IsError, "%s: %s", who, text)
		if fx.out != "" {
			assert.JSONEq(t, fx.out, text, who)
		}
		return
	case toolSharedOptInRead:
		require.Falsef(t, res.IsError, "%s default: %s", who, text)
		switch kind {
		case callermatrix.Owner:
			if fx.out != "" {
				assert.JSONEq(t, fx.out, text, who)
			}
		case callermatrix.Friend:
			assert.Contains(t, text, `"shared_left_out":true`, "friend default announces shared content left out")
			if !strings.Contains(text, sharedLeftOutNotice) && !strings.Contains(text, sharedAvailableNotice) {
				t.Fatalf("friend default carries neither shared-content notice: %q", text)
			}
			assert.False(t, sharedMatrixLeaksAlice(text), "friend default leaks shared data: %q", text)
		default:
			assert.False(t, sharedMatrixLeaksAlice(text), "%s leaks shared data: %q", who, text)
		}
		return
	case toolSharedNamedRead:
		switch kind {
		case callermatrix.Owner:
			require.Falsef(t, res.IsError, "owner: %s", text)
			if fx.out != "" {
				assert.JSONEq(t, fx.out, text, who)
			}
		case callermatrix.Friend:
			require.Falsef(t, res.IsError, "friend named shared board: %s", text)
			if fx.resp != nil {
				sharedMatrixHasAlice(t, text)
			}
		default:
			assert.Truef(t, res.IsError, "%s named shared board must be nonexistent: %s", who, text)
			assert.Falsef(t, sharedMatrixLeaksAlice(text), "%s leaks shared data: %q", who, text)
		}
		return
	case toolSharedShares:
		require.Falsef(t, res.IsError, "%s: %s", who, text)
		switch kind {
		case callermatrix.Owner:
			assert.Contains(t, text, `"owner_display_name":"Alice"`)
			assert.Contains(t, text, `"recipient_display_name":"Bob"`)
		case callermatrix.Friend:
			assert.Contains(t, text, `"owner_display_name":"Alice"`)
			assert.NotContains(t, text, `"recipient_display_name":"Bob"`)
		default:
			assert.Falsef(t, sharedMatrixLeaksAlice(text), "%s sees a share: %q", who, text)
			assert.NotContains(t, text, "Alice")
		}
		return
	case toolSharedCallerOwn:
		switch kind {
		case callermatrix.Owner:
			require.Falsef(t, res.IsError, "owner: %s", text)
		default:
			if !res.IsError {
				assert.Falsef(t, sharedMatrixLeaksAlice(text), "%s sees owner locations: %q", who, text)
			}
		}
		return
	case toolSharedOwnerOnly:
		switch kind {
		case callermatrix.Owner:
			require.Falsef(t, res.IsError, "owner: %s", text)
			if fx.out != "" {
				assert.JSONEq(t, fx.out, text, who)
			}
		default:
			assert.Falsef(t, sharedMatrixLeaksAlice(text), "%s sees owner data: %q", who, text)
			if !res.IsError && fx.out != "" {
				// Non-owner empty answers are fine; data answers are not.
				assert.NotEqual(t, fx.out, text, "%s sees the owner's answer", who)
			}
		}
		return
	case toolSharedOwnerWrite:
		switch kind {
		case callermatrix.Owner:
			require.Falsef(t, res.IsError, "owner write: %s", text)
			if fx.out != "" {
				assert.JSONEq(t, fx.out, text, who)
			}
		default:
			assert.Truef(t, res.IsError, "%s write on shared/foreign item must be refused: %s", who, text)
			assert.Falsef(t, sharedMatrixLeaksAlice(text), "%s write leaked owner data: %q", who, text)
		}
		return
	}
}

// TestAccessInventory_SupportAccessMatrix runs every agent tool as an admin in
// each support-access state: active, ended, for a different user, and none.
// Support access is available in the web UI only, so agent tools never send
// support metadata and all four states answer identically.
func TestAccessInventory_SupportAccessMatrix(t *testing.T) {
	fixtures := accessInventoryFixtures()
	ownerByToken := sharedMatrixOwnerByToken()
	for _, token := range []string{
		"ll_admin", "ll_admin_token", "ll_admin_nb", "ll_admin_agent", "grant-admin-sub",
	} {
		ownerByToken[token] = "admin"
	}
	adminSignIn := sharedMatrixCaller{name: "admin sign-in", owner: "admin", identity: "admin-sub", raw: "ll_admin", origin: apitoken.OriginSignIn, changeAccess: true}
	supportCallers := map[callermatrix.CallerKind][]sharedMatrixCaller{
		callermatrix.SupportActive:    {adminSignIn},
		callermatrix.SupportEnded:     {adminSignIn},
		callermatrix.SupportOtherUser: {adminSignIn},
		callermatrix.SupportNone:      {adminSignIn},
	}

	for _, name := range slices.Sorted(maps.Keys(toolAccessRules)) {
		fx, ok := fixtures[name]
		if !ok {
			t.Errorf("tool %s has no support-access caller-matrix fixture", name)
			continue
		}
		rule := toolAccessRules[name]
		t.Run(name, func(t *testing.T) {
			var wantErr bool
			var wantText string
			haveWant := false
			for _, kind := range callermatrix.SupportCallers() {
				for _, caller := range supportCallers[kind] {
					t.Run(string(kind)+"/"+caller.name, func(t *testing.T) {
						conn := &sharedMatrixConn{resp: fx.resp, rule: rule.shared, ownerByToken: ownerByToken}
						session := newSharedMatrixSession(t, conn, caller)
						res, text := toolRPCCallTool(t, session, name, fx.args)
						assert.Empty(t, conn.supportMDs, "agent tool must never send support metadata")
						for _, c := range conn.calls {
							assert.NotContains(t, c.method, "Support", "agent tool must never call a support-access RPC")
						}
						assert.False(t, sharedMatrixLeaksAlice(text), "admin support state leaked owner data: %q", text)
						if !haveWant {
							wantErr, wantText, haveWant = res.IsError, text, true
							return
						}
						assert.Equalf(t, wantErr, res.IsError, "support state must not change an agent tool answer: %s", text)
						assert.Equal(t, wantText, text, "support state must not change an agent tool answer")
					})
				}
			}
		})
	}
}
