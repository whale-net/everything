package main

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// accessInventoryKind is how a tool reaches leaflab-api.
type accessInventoryKind int

const (
	// accessInventoryRead forwards the caller's credential or grant; leaflab-api limits the data to the caller.
	accessInventoryRead accessInventoryKind = iota
	// accessInventoryShared reads the chip catalog, which every caller sees.
	accessInventoryShared
	// accessInventoryLocal reads LeafLab's built-in board knowledge and calls no API.
	accessInventoryLocal
	// accessInventoryWrite forwards the raw credential and needs change access.
	accessInventoryWrite
)

// toolSharedRule declares how one agent tool treats content another owner has
// shared with the caller. Every tool must name one so a tool cannot be added
// with no declared shared-content rule.
type toolSharedRule string

const (
	// toolSharedOptInRead: own-only by default with a left-out notice;
	// include_shared adds shared content naming its owner: a household member
	// gets a shared board as its owner does and shared locations with the
	// owner's sensors in them, an active friend sees view-limited board
	// content, a location viewer the shared locations and the owner's sensors
	// in them; former member, former grantee and unrelated get nothing.
	toolSharedOptInRead toolSharedRule = "own-only default with left-out notice; include_shared adds shared content naming its owner: household member gets a shared board as its owner does and shared locations, friend view-limited board content, location viewer shared locations and the owner's sensors in them; former member, former grantee and unrelated get nothing"
	// toolSharedNamedRead: naming a shared board gives a household member the
	// owner-level answer and an active friend the view-limited answer; a
	// location viewer, former member, former grantee or unrelated caller gets
	// NotFound.
	toolSharedNamedRead toolSharedRule = "named shared board: household member reads it as its owner does, active friend gets the view-limited answer; location viewer, former member, former grantee and unrelated get NotFound"
	// toolSharedShares: the caller's own share records in both directions.
	toolSharedShares toolSharedRule = "caller's own friend and household board and location share records in both directions; member sees the household shares with them and by them, active friend sees shares with them, former member, former grantee and unrelated see none"
	// toolSharedOwnerOnly: shared content gives no access to another owner's item.
	toolSharedOwnerOnly toolSharedRule = "shared content gives no access; household member, location viewer, friend, former member, former grantee and unrelated caller gets NotFound or a refusal"
	// toolSharedMemberWrite: a current household member may change a named
	// shared board and the change is attributed to the member.
	toolSharedMemberWrite toolSharedRule = "named shared board: a current household member may change it and the change is attributed to the member; location viewer, friend, former member, former grantee and unrelated refused"
	// toolSharedOwnerWrite: changes stay with the owner; a household member is
	// told so and nothing changes.
	toolSharedOwnerWrite toolSharedRule = "changes stay with the owner: a current household member is refused with the belongs-to-the-owner message and nothing changes; location viewer, friend, former member, former grantee and unrelated refused"
	// toolSharedCallerOwn: the caller's own account or items only; shared grants add nothing.
	toolSharedCallerOwn toolSharedRule = "caller's own account, locations or items only; shared grants add nothing"
	// toolSharedPublic: the shared catalog every caller sees alike.
	toolSharedPublic toolSharedRule = "shared catalog every caller sees alike"
	// toolSharedLocal: built-in knowledge with no user data and no API call.
	toolSharedLocal toolSharedRule = "built-in knowledge only; no user data and no API call"
)

// toolSupportRule declares how one agent tool treats support access. Agent
// tools never send or honour support metadata, so every tool answers as if no
// support access existed.
type toolSupportRule string

const (
	// toolSupportUnchanged: support access is available in the web UI only;
	// the tool forwards no support metadata and answers as with none.
	toolSupportUnchanged toolSupportRule = "support access is web UI only: the tool sends no support metadata and answers as if no support access existed"
)

// toolAccessRule is the declared access rule for one agent tool. target is the
// NFR 54209eca (reads) or 7b8eb3b6 (writes) target, OWN meaning the caller's own items.
type toolAccessRule struct {
	kind    accessInventoryKind
	target  string
	shared  toolSharedRule
	support toolSupportRule
}

// toolAccessRules is the access inventory for agent tools. Every registered
// tool needs a rule and every rule a tool (TestAccessInventory_EveryToolHasOneRule).
var toolAccessRules = map[string]toolAccessRule{
	"find_locations":  {kind: accessInventoryRead, target: "own by default; include_shared adds shared locations, their subtrees and the owner's sensors in them with owner names", shared: toolSharedOptInRead, support: toolSupportUnchanged},
	"find_sensors":    {kind: accessInventoryRead, target: "own by default; include_shared adds view-only shared with owner names", shared: toolSharedOptInRead, support: toolSupportUnchanged},
	"reading_summary": {kind: accessInventoryRead, target: "own by default; include_shared adds view-only shared with owner names and owners", shared: toolSharedOptInRead, support: toolSupportUnchanged},
	"reading_series":  {kind: accessInventoryRead, target: "own by default; include_shared adds view-only shared with owner names and owners", shared: toolSharedOptInRead, support: toolSupportUnchanged},

	"list_boards":               {kind: accessInventoryRead, target: "own by default; include_shared adds view-only shared with owner names", shared: toolSharedOptInRead, support: toolSupportUnchanged},
	"list_shares":               {kind: accessInventoryRead, target: "own friend and household board and location shares, both directions", shared: toolSharedShares, support: toolSupportUnchanged},
	"get_board":                 {kind: accessInventoryRead, target: "unchanged, own boards, history window", shared: toolSharedNamedRead, support: toolSupportUnchanged},
	"list_sensor_changes":       {kind: accessInventoryRead, target: "unchanged, own boards, history window", shared: toolSharedOwnerOnly, support: toolSupportUnchanged},
	"get_sensor_change":         {kind: accessInventoryRead, target: "unchanged, own boards, history window", shared: toolSharedOwnerOnly, support: toolSupportUnchanged},
	"get_sensor_wiring_history": {kind: accessInventoryRead, target: "unchanged, own boards, history window", shared: toolSharedOwnerOnly, support: toolSupportUnchanged},
	"get_enrolment_code_status": {kind: accessInventoryRead, target: "issuer, board only while owned", shared: toolSharedOwnerOnly, support: toolSupportUnchanged},
	"diagnose_board":            {kind: accessInventoryRead, target: "unchanged, own boards, history window", shared: toolSharedOwnerOnly, support: toolSupportUnchanged},
	"plan_mux_wiring":           {kind: accessInventoryRead, target: "unchanged, own boards, history window", shared: toolSharedNamedRead, support: toolSupportUnchanged},
	"list_chip_types":           {kind: accessInventoryShared, target: "unchanged, shared catalog", shared: toolSharedPublic, support: toolSupportUnchanged},
	"list_board_types":          {kind: accessInventoryLocal, target: "built-in board knowledge, no user data", shared: toolSharedLocal, support: toolSupportUnchanged},
	"get_board_description":     {kind: accessInventoryLocal, target: "built-in board knowledge, no user data", shared: toolSharedLocal, support: toolSupportUnchanged},
	"get_wiring":                {kind: accessInventoryLocal, target: "built-in board knowledge, no user data", shared: toolSharedLocal, support: toolSupportUnchanged},
	"troubleshoot_board":        {kind: accessInventoryLocal, target: "built-in board knowledge, no user data", shared: toolSharedLocal, support: toolSupportUnchanged},

	"push_device_config":    {kind: accessInventoryWrite, target: "board owner or current household member (incl. CRED); log under the caller", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"add_sensor_chip":       {kind: accessInventoryWrite, target: "board owner or current household member (incl. CRED)", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"rewire_chip":           {kind: accessInventoryWrite, target: "board owner or current household member (incl. CRED)", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"rename_board":          {kind: accessInventoryWrite, target: "board owner or current household member (incl. CRED)", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"rename_sensor":         {kind: accessInventoryWrite, target: "board owner or current household member (incl. CRED)", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"retire_sensor":         {kind: accessInventoryWrite, target: "board owner or current household member (incl. CRED)", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"place_sensor":          {kind: accessInventoryWrite, target: "board owner or current household member, into own or shared location only", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"set_board_region":      {kind: accessInventoryWrite, target: "board owner or current household member, into own or shared location only", shared: toolSharedMemberWrite, support: toolSupportUnchanged},
	"create_location":       {kind: accessInventoryWrite, target: "any user, under own location only; a member under the owner's shared location gets the belongs-to-the-owner refusal", shared: toolSharedCallerOwn, support: toolSupportUnchanged},
	"rename_location":       {kind: accessInventoryWrite, target: "owner only, own location; a member gets the belongs-to-the-owner refusal", shared: toolSharedOwnerWrite, support: toolSupportUnchanged},
	"move_location":         {kind: accessInventoryWrite, target: "owner only, own parent; a member gets the belongs-to-the-owner refusal", shared: toolSharedOwnerWrite, support: toolSupportUnchanged},
	"create_enrolment_code": {kind: accessInventoryWrite, target: "any user, incl. CRED", shared: toolSharedCallerOwn, support: toolSupportUnchanged},
	"create_repair_code":    {kind: accessInventoryWrite, target: "board owner, incl. CRED; a member gets the belongs-to-the-owner refusal", shared: toolSharedOwnerWrite, support: toolSupportUnchanged},
}

// accessInventoryAliceIDs are the item ids in the owner fixtures; alice owns them all.
var accessInventoryAliceIDs = map[int64]bool{2: true, 3: true, 4: true, 7: true, 8: true, 9: true, 21: true, 31: true}

// accessInventoryAliceNames are values only alice's fixture responses contain.
var accessInventoryAliceNames = []string{"porch", "Shed", "Barn", "soil", "ENROL-1", "REPAIR-1", "dev-1", "bus error"}

// accessInventoryOwners maps every token the MCP server may forward to its owner.
var accessInventoryOwners = map[string]string{
	"ll_alice": "alice", "ll_alice_grant": "alice", "ll_alice_agent": "alice", "grant-alice-sub": "alice",
	"ll_bob": "bob", "grant-bob-sub": "bob",
}

type accessInventoryCaller struct {
	name         string
	owner        string
	identity     string
	raw          string
	changeAccess bool
}

// forwardable is the set of tokens a call may carry for this caller: its own
// opaque credential or the grant exchanged for its subject, never a service identity.
func (c accessInventoryCaller) forwardable() []string {
	return []string{c.raw, "grant-" + c.identity}
}

var accessInventoryCallers = []accessInventoryCaller{
	{name: "alice credential", owner: "alice", identity: "alice-sub", raw: "ll_alice", changeAccess: true},
	{name: "alice agent grant", owner: "alice", identity: "alice-sub", raw: "ll_alice_grant"},
	{name: "alice opaque agent", owner: "alice", identity: "alice-sub", raw: "ll_alice_agent"},
	{name: "bob credential", owner: "bob", identity: "bob-sub", raw: "ll_bob", changeAccess: true},
}

// accessInventoryFixture is one tool call with the response alice's data gets.
type accessInventoryFixture struct {
	args string
	resp proto.Message
	out  string
}

// accessInventoryFixtures reuses the tool tables: write and owner-read cases
// carry responses and expected output, reading tools carry only arguments.
func accessInventoryFixtures() map[string]accessInventoryFixture {
	fixtures := map[string]accessInventoryFixture{}
	for _, tc := range slices.Concat(toolRPCWriteCases(), toolRPCReadCases()) {
		fixtures[tc.tool] = accessInventoryFixture{args: tc.args, resp: tc.resp, out: tc.out}
	}
	for _, tc := range readingToolsOwnerCases() {
		fixtures[tc.tool] = accessInventoryFixture{args: tc.args}
	}
	fixtures["diagnose_board"] = accessInventoryFixture{args: `{"board_id":3}`}
	fixtures["plan_mux_wiring"] = accessInventoryFixture{args: `{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`}
	fixtures["list_board_types"] = accessInventoryFixture{args: `{}`}
	fixtures["get_board_description"] = accessInventoryFixture{args: `{"board_type":"elegoo_esp32"}`}
	fixtures["get_wiring"] = accessInventoryFixture{args: `{"board_type":"elegoo_esp32","part":"SHT31-D"}`}
	fixtures["troubleshoot_board"] = accessInventoryFixture{args: `{"board_type":"elegoo_esp32","symptom":"no network"}`}
	return fixtures
}

// accessInventoryTouchesAlice reports whether a request names one of alice's
// items through any *_id or *_ids field, at any depth.
func accessInventoryTouchesAlice(m protoreflect.Message) bool {
	touched := false
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		var values []protoreflect.Value
		if fd.IsList() {
			for i := range v.List().Len() {
				values = append(values, v.List().Get(i))
			}
		} else {
			values = []protoreflect.Value{v}
		}
		isID := strings.HasSuffix(string(fd.Name()), "_id") || strings.HasSuffix(string(fd.Name()), "_ids")
		for _, val := range values {
			switch {
			case fd.Message() != nil:
				touched = accessInventoryTouchesAlice(val.Message()) || touched
			case isID && (fd.Kind() == protoreflect.Int64Kind || fd.Kind() == protoreflect.Int32Kind):
				touched = touched || accessInventoryAliceIDs[val.Int()]
			}
		}
		return true
	})
	return touched
}

// accessInventoryConn stands in for leaflab-api. Shared reads answer everyone;
// alice's items answer only alice and are NotFound for anyone else.
type accessInventoryConn struct {
	grpc.ClientConnInterface

	mu     sync.Mutex
	calls  []toolRPCCall
	resp   proto.Message
	shared bool
}

func (c *accessInventoryConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	token, _ := ctx.Value(writeGateTokenKey{}).(string)
	req := args.(proto.Message)
	c.calls = append(c.calls, toolRPCCall{method: method, req: proto.Clone(req), token: token})

	owner, known := accessInventoryOwners[token]
	if !known {
		return status.Error(codes.Unauthenticated, "unknown credential")
	}
	if !c.shared && owner != "alice" {
		if accessInventoryTouchesAlice(req.ProtoReflect()) {
			return status.Error(codes.NotFound, "item not found")
		}
		return nil
	}
	if c.resp != nil {
		proto.Merge(reply.(proto.Message), c.resp)
	}
	return nil
}

// accessInventorySubjectExchanger gives each verified subject its own grant token.
type accessInventorySubjectExchanger struct{}

func (accessInventorySubjectExchanger) Exchange(_ context.Context, subject string) (string, *grpcauth.Claims, error) {
	return "grant-" + subject, nil, nil
}

func newAccessInventorySession(t *testing.T, conn *accessInventoryConn, caller accessInventoryCaller) *mcp.ClientSession {
	t.Helper()
	orig := withUserToken
	withUserToken = func(ctx context.Context, token string) context.Context {
		return context.WithValue(ctx, writeGateTokenKey{}, token)
	}
	t.Cleanup(func() { withUserToken = orig })

	handler, err := NewMCPHandlerWithOptions(Config{}, leaflabapipb.NewLeafLabAPIClient(conn),
		&fakeTokenVerifier{caller: CallerIdentity{Identity: caller.identity, Origin: apitoken.OriginSignIn, HasChangeAccess: caller.changeAccess}},
		accessInventorySubjectExchanger{})
	require.NoError(t, err)
	return connectWriteGate(t, handler, caller.raw)
}

// The registry matches the registered tools, and the write flag matches each tool's kind.
func TestAccessInventory_EveryToolHasOneRule(t *testing.T) {
	handler, err := NewMCPHandler(Config{}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn, HasChangeAccess: true}})
	require.NoError(t, err)
	listed, err := connectWriteGate(t, handler, "ll_opaque").ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	require.Empty(t, listed.NextCursor, "every tool must be checked")

	registered := map[string]bool{}
	for _, tool := range listed.Tools {
		registered[tool.Name] = true
		rule, ok := toolAccessRules[tool.Name]
		if !ok {
			t.Errorf("tool %s has no declared access rule", tool.Name)
			continue
		}
		_, isWrite := tool.Meta[writeRPCsMetaKey]
		assert.Equal(t, rule.kind == accessInventoryWrite, isWrite, "tool %s: write flag disagrees with its rule", tool.Name)
		assert.Contains(t, map[toolSharedRule]bool{
			toolSharedOptInRead: true, toolSharedNamedRead: true, toolSharedShares: true,
			toolSharedOwnerOnly: true, toolSharedMemberWrite: true, toolSharedOwnerWrite: true,
			toolSharedCallerOwn: true, toolSharedPublic: true, toolSharedLocal: true,
		}, rule.shared, "tool %s has no declared shared-content rule", tool.Name)
		assert.Contains(t, map[toolSupportRule]bool{
			toolSupportUnchanged: true,
		}, rule.support, "tool %s has no declared support-access rule", tool.Name)
		assert.NotContains(t, tool.Name, "release", "no agent tool may release a board")
		assert.NotContains(t, strings.ToLower(tool.Name), "support", "no agent tool may offer support access")
		desc := strings.ToLower(tool.Description)
		assert.NotContains(t, desc, "start support", "no agent tool may offer support access")
		assert.NotContains(t, desc, "end support", "no agent tool may offer support access")
		assert.NotContains(t, desc, "support_access", "no agent tool may offer support access")
		if strings.Contains(desc, "support access") && !strings.Contains(tool.Description, supportAccessScopeNote) {
			t.Errorf("tool %s description offers support access: %q", tool.Name, tool.Description)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(toolAccessRules)) {
		if !registered[name] {
			t.Errorf("access rule for %s names no registered tool", name)
		}
	}
}

// Every tool, for every caller, gives exactly its rule: the caller's own
// token reaches the API, other owners' items are NotFound, and no
// other-owner data appears in the result.
func TestAccessInventory_TwoOwnerMatrix(t *testing.T) {
	fixtures := accessInventoryFixtures()
	for _, name := range slices.Sorted(maps.Keys(toolAccessRules)) {
		rule := toolAccessRules[name]
		fx, ok := fixtures[name]
		if !ok {
			t.Errorf("tool %s has no two-owner fixture", name)
			continue
		}
		for _, caller := range accessInventoryCallers {
			t.Run(name+"/"+caller.name, func(t *testing.T) {
				conn := &accessInventoryConn{resp: fx.resp, shared: rule.kind == accessInventoryShared}
				session := newAccessInventorySession(t, conn, caller)

				res, text := toolRPCCallTool(t, session, name, fx.args)

				for _, c := range conn.calls {
					assert.Contains(t, caller.forwardable(), c.token, "%s must carry the caller's own credential or grant", c.method)
				}
				if rule.kind == accessInventoryWrite && !caller.changeAccess {
					assert.True(t, res.IsError, text)
					assert.Equal(t, noChangeAccessMsg, text)
					assert.Empty(t, conn.calls, "a refused write must not reach leaflab-api")
					return
				}
				if rule.kind == accessInventoryLocal {
					require.False(t, res.IsError, text)
					assert.Empty(t, conn.calls, "built-in board knowledge must not reach leaflab-api")
					for _, marker := range accessInventoryAliceNames {
						assert.NotContains(t, text, marker, "another owner's data leaked")
					}
					return
				}
				require.NotEmpty(t, conn.calls)

				if caller.owner == "alice" || rule.kind == accessInventoryShared {
					require.False(t, res.IsError, text)
					if fx.out != "" {
						out, err := json.Marshal(res.StructuredContent)
						require.NoError(t, err)
						assert.JSONEq(t, fx.out, string(out))
					}
					return
				}

				// Another owner: NotFound when the call names alice's items, otherwise an empty answer.
				if accessInventoryTouchesAlice(conn.calls[0].req.ProtoReflect()) {
					require.True(t, res.IsError, text)
					assert.True(t, strings.HasPrefix(text, name+": NotFound: "), text)
				} else {
					assert.False(t, res.IsError, text)
				}
				for _, marker := range accessInventoryAliceNames {
					assert.NotContains(t, text, marker, "another owner's data leaked")
				}
			})
		}
	}
}

// The protected-resource metadata is public and carries no LeafLab data.
func TestAccessInventory_DiscoveryDocumentIsPublic(t *testing.T) {
	cfg := Config{PublicURL: "https://leaflab-mcp.example.test", AuthServerURL: "https://auth.example.test"}
	handler, err := NewMCPHandler(cfg, &fakeLeafLabClient{}, &fakeTokenVerifier{})
	require.NoError(t, err)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + auth.ProtectedResourceMetadataPath)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	lower := strings.ToLower(string(body))
	for _, word := range []string{"board", "sensor", "reading", "location", "owner"} {
		assert.NotContains(t, lower, word)
	}
}

// Server instructions tell an agent that support access is web UI only.
func TestAccessInventory_ServerInstructionsSaySupportAccessIsWebUIOnly(t *testing.T) {
	handler, err := NewMCPHandler(Config{}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn, HasChangeAccess: true}})
	require.NoError(t, err)
	session := connectWriteGate(t, handler, "ll_opaque")
	res := session.InitializeResult()
	require.NotNil(t, res)
	assert.Contains(t, res.Instructions, "Support access is available in the web UI only")
	assert.Contains(t, ServerInstructions, "Support access is available in the web UI only")
}
