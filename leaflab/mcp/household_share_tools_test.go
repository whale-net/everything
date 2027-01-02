package main

import (
	"context"
	"encoding/json"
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

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// householdShareConn stands in for the leaflab-api connection, answering each
// RPC from a per-method map and recording calls with their bearer credential.
type householdShareConn struct {
	grpc.ClientConnInterface

	mu        sync.Mutex
	calls     []toolRPCCall
	responses map[string]proto.Message
	err       error
}

func (c *householdShareConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	token, _ := ctx.Value(writeGateTokenKey{}).(string)
	c.calls = append(c.calls, toolRPCCall{method: method, req: proto.Clone(args.(proto.Message)), token: token})
	if c.err != nil {
		return c.err
	}
	if resp := c.responses[method]; resp != nil {
		proto.Merge(reply.(proto.Message), resp)
	}
	return nil
}

// callsTo returns the recorded calls for one RPC name.
func (c *householdShareConn) callsTo(rpc string) []toolRPCCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []toolRPCCall
	for _, call := range c.calls {
		if strings.HasSuffix(call.method, "/"+rpc) {
			out = append(out, call)
		}
	}
	return out
}

// newHouseholdShareToolSession serves the production handler to a caller
// presenting toolRPCCredential, with the setup-change tools registered when
// setupChanges is set.
func newHouseholdShareToolSession(t *testing.T, conn *householdShareConn, changeAccess, setupChanges bool) *mcp.ClientSession {
	t.Helper()
	orig := withUserToken
	withUserToken = func(ctx context.Context, token string) context.Context {
		return context.WithValue(ctx, writeGateTokenKey{}, token)
	}
	t.Cleanup(func() { withUserToken = orig })

	handler, err := NewMCPHandlerWithOptions(
		Config{SetupAgentChangesEnabled: setupChanges},
		leaflabapipb.NewLeafLabAPIClient(conn),
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "member-sub", Origin: "sign_in", HasChangeAccess: changeAccess}},
		writeGateExchanger{},
	)
	require.NoError(t, err)
	return connectWriteGate(t, handler, toolRPCCredential)
}

// householdShareJSON decodes one tool's JSON text output.
func householdShareJSON(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &out), "tool output must be JSON: %s", text)
	return out
}

// householdShareSavedView is one household grant as ListShares returns it to a
// member: a board shared help-run and a location shared view-only.
func householdShareSavedView() *leaflabapipb.ListSharesResponse {
	return &leaflabapipb.ListSharesResponse{
		SharedWithMe: []*leaflabapipb.SharedWithMeShare{{
			HouseholdShareId: 31, ShareKind: leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
			TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_BOARD,
			TargetId:   3, TargetName: "porch", BoardId: 3, BoardName: "porch",
			OwnerDisplayName: "Alice", ViewOnly: false,
			Access: leaflabapipb.SharedAccess_SHARED_ACCESS_HELP_RUN, Since: toolRPCTime,
		}, {
			HouseholdShareId: 32, ShareKind: leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
			TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION,
			TargetId:   9, TargetName: "Garden",
			OwnerDisplayName: "Alice", ViewOnly: true,
			Access: leaflabapipb.SharedAccess_SHARED_ACCESS_VIEW, Since: toolRPCTime,
		}},
		SharedByMe: []*leaflabapipb.SharedByMeShare{{
			HouseholdShareId: 33, ShareKind: leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
			TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_BOARD,
			TargetId:   4, TargetName: "shed", BoardId: 4, BoardName: "shed",
			SharedWithDisplayName: "Household", ViewOnly: false,
			Access: leaflabapipb.SharedAccess_SHARED_ACCESS_HELP_RUN, Since: toolRPCTime,
		}},
	}
}

// list_shares tells an agent what household shares it has, view or help-run,
// by name and owner, in both directions.
func TestHouseholdShareTools_ListSharesCoversHouseholdAndLocation(t *testing.T) {
	conn := &householdShareConn{responses: map[string]proto.Message{
		apiMethodPrefix + "ListShares": householdShareSavedView(),
	}}
	session := newHouseholdShareToolSession(t, conn, false, false)

	res, text := toolRPCCallTool(t, session, "list_shares", `{}`)

	require.False(t, res.IsError, text)
	assert.Contains(t, text, `"household_share_id":31`)
	assert.Contains(t, text, `"share_kind":"household"`)
	assert.Contains(t, text, `"target_kind":"location"`)
	assert.Contains(t, text, `"target_name":"Garden"`)
	assert.Contains(t, text, `"access":"help-run"`)
	assert.Contains(t, text, `"access":"view"`)
	assert.Contains(t, text, `"owner_display_name":"Alice"`)
	assert.Contains(t, text, `"shared_with_display_name":"Household"`)
}

// A member's opt-in reads leave household content out by default, say it was
// left out, and offer it when the member owns nothing matching.
func TestHouseholdShareTools_MemberDefaultLeavesHouseholdContentOut(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
		rpc  string
		resp proto.Message
	}{
		{
			name: "list_boards", tool: "list_boards", args: `{}`, rpc: "ListBoardsWithState",
			resp: &leaflabapipb.ListBoardsWithStateResponse{
				Boards: []*leaflabapipb.BoardWithState{{
					BoardId: 10, DeviceId: "dev-a", BoardName: "A Board", OwnedByCaller: true,
					OwnerDisplayName: "Member", AccessLevel: "change",
				}},
				SharedLeftOut: true,
			},
		},
		{
			name: "find_locations", tool: "find_locations", args: `{}`, rpc: "GetRegionTree",
			resp: &leaflabapipb.GetRegionTreeResponse{
				Regions: []*leaflabapipb.RegionTreeNode{{
					RegionId: 5, Name: "Mine", FullPath: "Mine",
					OwnerDisplayName: "Member", AccessLevel: "change",
				}},
				SharedLeftOut: true,
			},
		},
		{
			name: "find_sensors", tool: "find_sensors", args: `{}`, rpc: "ListSensors",
			resp: &leaflabapipb.ListSensorsResponse{
				Sensors: []*leaflabapipb.SensorSummary{{
					SensorId: 1, SensorName: "mine-temp", BoardId: 10, BoardName: "A Board",
					SensorType: "temperature", Unit: "C", OwnerDisplayName: "Member", AccessLevel: "change",
				}},
				SharedLeftOut: true,
			},
		},
		{
			name: "reading_summary", tool: "reading_summary",
			args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`,
			rpc:  "QueryReadings",
			resp: &leaflabapipb.QueryReadingsResponse{
				TimeZone: "UTC",
				Series: []*leaflabapipb.ReadingSeries{{
					Label: "mine-temp", SensorId: 1, SensorType: "temperature", Unit: "C",
					OwnerDisplayName: "Member", AccessLevel: "change",
				}},
				SharedLeftOut: true,
			},
		},
		{
			name: "reading_series", tool: "reading_series",
			args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`,
			rpc:  "QueryReadings",
			resp: &leaflabapipb.QueryReadingsResponse{
				TimeZone: "UTC",
				Series: []*leaflabapipb.ReadingSeries{{
					Label: "mine-temp", SensorId: 1, SensorType: "temperature", Unit: "C",
					OwnerDisplayName: "Member", AccessLevel: "change",
				}},
				SharedLeftOut: true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &householdShareConn{responses: map[string]proto.Message{apiMethodPrefix + tc.rpc: tc.resp}}
			session := newHouseholdShareToolSession(t, conn, false, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			require.False(t, res.IsError, text)
			calls := conn.callsTo(tc.rpc)
			require.Len(t, calls, 1)
			assert.False(t, householdShareReqIncludeShared(t, tc.rpc, calls[0].req),
				"default must ask for own content only")
			assert.Contains(t, text, `"shared_left_out":true`)
			assert.Contains(t, text, sharedLeftOutNotice)
		})
	}
}

// householdShareReqIncludeShared reports the include_shared flag of one request.
func householdShareReqIncludeShared(t *testing.T, rpc string, req proto.Message) bool {
	t.Helper()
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
	t.Fatalf("unsupported request type %T for %s", req, rpc)
	return false
}

// A member who owns nothing matching a location search is offered shared
// locations; include_shared asks GetRegionTree for them and names the owner
// and access level of each row.
func TestHouseholdShareTools_FindLocationsOwnOnlyDefaultLeavesSharedOut(t *testing.T) {
	conn := &householdShareConn{responses: map[string]proto.Message{
		apiMethodPrefix + "GetRegionTree": &leaflabapipb.GetRegionTreeResponse{SharedLeftOut: true},
	}}
	session := newHouseholdShareToolSession(t, conn, false, false)

	res, text := toolRPCCallTool(t, session, "find_locations", `{}`)

	require.False(t, res.IsError, text)
	assert.Contains(t, text, `"shared_left_out":true`)
	assert.Contains(t, text, sharedAvailableNotice)
	assert.NotContains(t, text, sharedLeftOutNotice)
	calls := conn.callsTo("GetRegionTree")
	require.Len(t, calls, 1)
	req, ok := calls[0].req.(*leaflabapipb.GetRegionTreeRequest)
	require.True(t, ok)
	assert.False(t, req.GetIncludeShared(), "default must ask for own locations only")
}

// include_shared asks GetRegionTree for household-shared locations and names
// the owner and access level of each row.
func TestHouseholdShareTools_FindLocationsIncludeSharedNamesOwner(t *testing.T) {
	conn := &householdShareConn{responses: map[string]proto.Message{
		apiMethodPrefix + "GetRegionTree": &leaflabapipb.GetRegionTreeResponse{
			Regions: []*leaflabapipb.RegionTreeNode{{
				RegionId: 9, Name: "Garden", FullPath: "Garden",
				OwnerDisplayName: "Alice", AccessLevel: "view",
				SensorCount: 1, InclusiveSensorCount: 2,
				Children: []*leaflabapipb.RegionTreeNode{{
					RegionId: 10, Name: "Bed", FullPath: "Garden / Bed",
					OwnerDisplayName: "Alice", AccessLevel: "view",
				}},
			}},
		},
	}}
	session := newHouseholdShareToolSession(t, conn, false, false)

	res, text := toolRPCCallTool(t, session, "find_locations", `{"include_shared":true}`)

	require.False(t, res.IsError, text)
	assert.Contains(t, text, `"id":9`)
	assert.Contains(t, text, `"id":10`)
	assert.Contains(t, text, `"owner_display_name":"Alice"`)
	assert.Contains(t, text, `"access_level":"view"`)
	assert.Contains(t, text, `"owners":[{"access_level":"view","owner_display_name":"Alice"}]`)
	assert.NotContains(t, text, `"shared_left_out":true`)
	assert.NotContains(t, text, sharedLeftOutNotice)
	calls := conn.callsTo("GetRegionTree")
	require.Len(t, calls, 1)
	req, ok := calls[0].req.(*leaflabapipb.GetRegionTreeRequest)
	require.True(t, ok)
	assert.True(t, req.GetIncludeShared())
}

// A location-only viewer gets the shared location and its subtree by opt-in,
// and names its owner and view access; naming the location needs no
// include_shared.
func TestHouseholdShareTools_LocationViewerNamesOwner(t *testing.T) {
	sharedLocation := &leaflabapipb.GetRegionTreeResponse{
		Regions: []*leaflabapipb.RegionTreeNode{{
			RegionId: 9, Name: "Garden", FullPath: "Garden",
			OwnerDisplayName: "Alice", AccessLevel: "view",
		}},
	}

	t.Run("include_shared", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetRegionTree": sharedLocation,
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "find_locations", `{"include_shared":true}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"view"`)
		assert.Contains(t, text, `"owners":[{"access_level":"view","owner_display_name":"Alice"}]`)
		calls := conn.callsTo("GetRegionTree")
		require.Len(t, calls, 1)
		req, ok := calls[0].req.(*leaflabapipb.GetRegionTreeRequest)
		require.True(t, ok)
		assert.True(t, req.GetIncludeShared())
	})

	t.Run("named shared location", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetRegionTree": sharedLocation,
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "find_locations", `{"root_region_id":9}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"id":9`)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"view"`)
		assert.NotContains(t, text, `"shared_left_out":true`)
		calls := conn.callsTo("GetRegionTree")
		require.Len(t, calls, 1)
		req, ok := calls[0].req.(*leaflabapipb.GetRegionTreeRequest)
		require.True(t, ok)
		assert.Equal(t, int64(9), req.GetRootRegionId())
		assert.False(t, req.GetIncludeShared(), "naming the shared location needs no include_shared")
	})
}

// A board named by id that belongs to another owner says whose it is and that
// a household member may help run it: get_board, diagnose_board and
// plan_mux_wiring all name the owner and access level.
func TestHouseholdShareTools_NamedSharedBoardNamesOwnerAndHelpRun(t *testing.T) {
	detail := func() *leaflabapipb.GetBoardDetailResponse {
		return &leaflabapipb.GetBoardDetailResponse{
			BoardId: 3, DeviceId: "dev-1", BoardName: "porch",
			OwnerDisplayName: "Alice", AccessLevel: "change",
		}
	}

	t.Run("get_board", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetBoardDetail": detail(),
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "get_board", `{"board_id":3}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"change"`)
	})

	t.Run("diagnose_board", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetBoardDetail":         detail(),
			apiMethodPrefix + "GetBoardFirmwareStatus": &leaflabapipb.GetBoardFirmwareStatusResponse{},
			apiMethodPrefix + "ListBoardsWithState":    &leaflabapipb.ListBoardsWithStateResponse{},
			apiMethodPrefix + "ListSensorChanges":      &leaflabapipb.ListSensorChangesResponse{},
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "diagnose_board", `{"board_id":3}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"change"`)
	})

	t.Run("plan_mux_wiring", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetBoardDetail": detail(),
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "plan_mux_wiring", `{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"change"`)
	})
}

// A member's reading reads name the owner in rows, in the owners list and on
// both extremes of a summary; a location-only viewer's series names the owner
// with view access.
func TestHouseholdShareTools_ReadsNameOwnerInRowsSummariesAndExtremes(t *testing.T) {
	series := func(access string) *leaflabapipb.ReadingSeries {
		return &leaflabapipb.ReadingSeries{
			Label: "porch temp", SensorId: 2, BoardId: 3, SensorType: "temperature", Unit: "C",
			SensorName: "porch temp", BoardName: "porch", LocationPaths: []string{"Garden"},
			OwnerDisplayName: "Alice", AccessLevel: access,
			Points: []*leaflabapipb.SeriesPoint{{
				Time: toolRPCTime, Average: 20.5, Min: 19, Max: 22, Count: 2,
				MinTime: toolRPCTime, MaxTime: toolRPCTime,
				MinSensorId: 2, MaxSensorId: 2,
				MinSensorLabel: "porch temp", MaxSensorLabel: "porch temp",
				MinOwnerDisplayName: "Alice", MaxOwnerDisplayName: "Alice",
			}},
		}
	}

	t.Run("reading_summary as member", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "QueryReadings": &leaflabapipb.QueryReadingsResponse{
				TimeZone: "UTC",
				Series:   []*leaflabapipb.ReadingSeries{series("change")},
				Owners:   []*leaflabapipb.ContentOwner{{OwnerDisplayName: "Alice", AccessLevel: "change"}},
			},
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "reading_summary",
			`{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC","include_shared":true}`)

		require.False(t, res.IsError, text)
		calls := conn.callsTo("QueryReadings")
		require.Len(t, calls, 1)
		req, ok := calls[0].req.(*leaflabapipb.QueryReadingsRequest)
		require.True(t, ok)
		assert.True(t, req.GetIncludeShared(), "include_shared must reach the API")

		out := householdShareJSON(t, text)
		rows := out["series"].([]any)
		require.Len(t, rows, 1)
		row := rows[0].(map[string]any)
		assert.Equal(t, "Alice", row["owner_display_name"])
		assert.Equal(t, "change", row["access_level"])
		assert.Equal(t, "Alice", row["highest"].(map[string]any)["owner_display_name"])
		assert.Equal(t, "Alice", row["lowest"].(map[string]any)["owner_display_name"])
		owners := out["owners"].([]any)
		require.Len(t, owners, 1)
		assert.Equal(t, "Alice", owners[0].(map[string]any)["owner_display_name"])
		assert.Equal(t, "change", owners[0].(map[string]any)["access_level"])
	})

	t.Run("reading_series as location viewer", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "QueryReadings": &leaflabapipb.QueryReadingsResponse{
				TimeZone: "UTC",
				Series:   []*leaflabapipb.ReadingSeries{series("view")},
				Owners:   []*leaflabapipb.ContentOwner{{OwnerDisplayName: "Alice", AccessLevel: "view"}},
			},
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "reading_series",
			`{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC","include_shared":true}`)

		require.False(t, res.IsError, text)
		out := householdShareJSON(t, text)
		rows := out["series"].([]any)
		require.Len(t, rows, 1)
		row := rows[0].(map[string]any)
		assert.Equal(t, "Alice", row["owner_display_name"])
		assert.Equal(t, "view", row["access_level"])
		assert.Equal(t, []any{"Garden"}, row["location_paths"])
		owners := out["owners"].([]any)
		require.Len(t, owners, 1)
		assert.Equal(t, "Alice", owners[0].(map[string]any)["owner_display_name"])
		assert.Equal(t, "view", owners[0].(map[string]any)["access_level"])
	})
}

// A member's write on a named shared board reaches the API with the member's
// own credential.
func TestHouseholdShareTools_MemberWriteReachesAPI(t *testing.T) {
	conn := &householdShareConn{responses: map[string]proto.Message{
		apiMethodPrefix + "RenameBoard": &leaflabapipb.RenameBoardResponse{},
	}}
	session := newHouseholdShareToolSession(t, conn, true, false)

	res, text := toolRPCCallTool(t, session, "rename_board", `{"board_id":3,"name":"porch"}`)

	require.False(t, res.IsError, text)
	assert.Equal(t, `{"ok":true}`, text)
	calls := conn.callsTo("RenameBoard")
	require.Len(t, calls, 1)
	assert.Equal(t, toolRPCCredential, calls[0].token, "the member's own credential reaches the API")
	req, ok := calls[0].req.(*leaflabapipb.RenameBoardRequest)
	require.True(t, ok)
	assert.Equal(t, int64(3), req.GetBoardId())
}

// The agent proposal tools serve a member's shared board: get_board_configuration
// describes it, propose_board_change reaches the API with the member's
// credential and applies nothing, its refusal passes through, and
// get_board_change_status reports the proposal.
func TestHouseholdShareTools_MemberProposalToolsOnSharedBoard(t *testing.T) {
	t.Run("get_board_configuration describes a shared board the member helps run", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetBoardDetail": &leaflabapipb.GetBoardDetailResponse{
				BoardId: 3, DeviceId: "dev-1", BoardName: "porch",
				OwnerDisplayName: "Alice", AccessLevel: "change",
			},
		}}
		session := newHouseholdShareToolSession(t, conn, false, true)

		res, text := toolRPCCallTool(t, session, "get_board_configuration", `{"board_id":3}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"board_id":3`)
		assert.Contains(t, text, `"name":"porch"`)
		assert.Contains(t, text, `"offered_changes"`)
		calls := conn.callsTo("GetBoardDetail")
		require.Len(t, calls, 1)
		assert.Equal(t, toolRPCCredential, calls[0].token, "the member's own credential reaches the API")
	})

	t.Run("propose_board_change carries the change with the member's credential", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "ProposeSetupChange": &leaflabapipb.ProposeSetupChangeResponse{
				Proposal:    &leaflabapipb.SetupChangeProposal{ProposalId: 77},
				ApprovalUrl: "https://leaflab.example/agent-changes/77",
			},
		}}
		session := newHouseholdShareToolSession(t, conn, true, true)

		res, text := toolRPCCallTool(t, session, "propose_board_change",
			`{"kind":"rename_board","rename_board":{"board_id":3,"name":"porch"}}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"proposal_id":77`)
		assert.Contains(t, text, `"approval_url":"https://leaflab.example/agent-changes/77"`)
		calls := conn.callsTo("ProposeSetupChange")
		require.Len(t, calls, 1)
		assert.Equal(t, toolRPCCredential, calls[0].token, "the member's own credential reaches the API")
		req, ok := calls[0].req.(*leaflabapipb.ProposeSetupChangeRequest)
		require.True(t, ok)
		assert.Equal(t, int64(3), req.GetRenameBoard().GetBoardId())
		assert.Len(t, conn.calls, 1, "a proposal applies nothing: no write RPC is called")
	})

	t.Run("propose_board_change refusal passes through", func(t *testing.T) {
		cases := []struct {
			name string
			msg  string
		}{
			{"owner's setup-agent setting off", "the board's owner has not allowed setup-agent changes; the owner can allow them in LeafLab settings"},
			{"action stays with the owner", "this action belongs to the owner: place this sensor in a location shared with the household"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				conn := &householdShareConn{err: status.Error(codes.PermissionDenied, tc.msg)}
				session := newHouseholdShareToolSession(t, conn, true, true)

				res, text := toolRPCCallTool(t, session, "propose_board_change",
					`{"kind":"rename_board","rename_board":{"board_id":3,"name":"porch"}}`)

				assert.True(t, res.IsError, text)
				assert.Equal(t, "propose_board_change: PermissionDenied: "+tc.msg, text)
				require.Len(t, conn.calls, 1)
				assert.Equal(t, toolRPCCredential, conn.calls[0].token)
			})
		}
	})

	t.Run("get_board_change_status reports the proposal", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetSetupChangeProposal": &leaflabapipb.GetSetupChangeProposalResponse{
				Proposal: &leaflabapipb.SetupChangeProposal{
					ProposalId: 77,
					State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
				},
			},
		}}
		session := newHouseholdShareToolSession(t, conn, true, true)

		res, text := toolRPCCallTool(t, session, "get_board_change_status", `{"proposal_id":77}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"proposal_id":77`)
		assert.Contains(t, text, `"status":"awaiting_approval"`)
	})
}

// An owner-only action is refused with the API's 'belongs to the owner'
// message, unchanged, so the agent can tell the user.
func TestHouseholdShareTools_OwnerOnlyRefusalPassesThrough(t *testing.T) {
	const refusal = "this action belongs to the owner: re-pair this board"
	conn := &householdShareConn{err: status.Error(codes.PermissionDenied, refusal)}
	session := newHouseholdShareToolSession(t, conn, true, false)

	res, text := toolRPCCallTool(t, session, "create_repair_code", `{"board_id":3}`)

	assert.True(t, res.IsError, text)
	assert.Equal(t, "create_repair_code: PermissionDenied: "+refusal, text)
	require.Len(t, conn.calls, 1)
	assert.Equal(t, toolRPCCredential, conn.calls[0].token)
}

// Every write tool's description tells the agent to say whose item it is, ask
// before changing anything, and that owner-only actions are refused.
func TestHouseholdShareTools_WriteToolDescriptionsAskBeforeChange(t *testing.T) {
	handler, err := NewMCPHandler(Config{SetupAgentChangesEnabled: true}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: "sign_in", HasChangeAccess: true}})
	require.NoError(t, err)
	listed, err := connectWriteGate(t, handler, "ll_opaque").ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)

	described := map[string]string{}
	for _, tool := range listed.Tools {
		described[tool.Name] = tool.Description
	}
	checked := 0
	for _, tc := range toolRPCWriteCases() {
		desc, ok := described[tc.tool]
		require.True(t, ok, "write tool %s must be registered", tc.tool)
		assert.Contains(t, desc, "ask the user before changing anything", "tool %s", tc.tool)
		assert.Contains(t, desc, "belongs to the owner", "tool %s", tc.tool)
		checked++
	}
	assert.Equal(t, len(toolRPCWriteCases()), checked, "every write tool must be checked")

	proposal := described["propose_board_change"]
	require.NotEmpty(t, proposal, "propose_board_change must be registered")
	assert.Contains(t, proposal, "ask the user before changing anything")
	assert.Contains(t, proposal, "belongs to the owner")
	assert.Contains(t, proposal, "recorded under the user it was proposed for")

	assert.Contains(t, described["list_shares"], "Nothing here creates or changes a household or a share")
}

// A former member's existing credential gets the same not-found answer as an
// unrelated caller for a named shared board, its locations and its
// configuration, and on a write; nothing is returned or changed.
func TestHouseholdShareTools_FormerMemberRefusedWithExistingCredential(t *testing.T) {
	cases := []struct {
		name         string
		tool         string
		args         string
		setupChanges bool
		changeAccess bool
	}{
		{name: "get_board", tool: "get_board", args: `{"board_id":3}`},
		{name: "find_locations include_shared", tool: "find_locations", args: `{"include_shared":true}`},
		{name: "get_board_configuration", tool: "get_board_configuration", args: `{"board_id":3}`, setupChanges: true},
		{name: "rename_board", tool: "rename_board", args: `{"board_id":3,"name":"porch"}`, changeAccess: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &householdShareConn{err: status.Error(codes.NotFound, "item not found")}
			session := newHouseholdShareToolSession(t, conn, tc.changeAccess, tc.setupChanges)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			assert.True(t, res.IsError, "an ended household grant must not return data")
			assert.Equal(t, tc.tool+": NotFound: item not found", text)
			require.NotEmpty(t, conn.calls)
			assert.NotEmpty(t, conn.calls[0].token, "the former member's existing credential still reaches the API")
		})
	}

	t.Run("list_shares is empty after the grant ends", func(t *testing.T) {
		conn := &householdShareConn{responses: map[string]proto.Message{
			apiMethodPrefix + "ListShares": &leaflabapipb.ListSharesResponse{},
		}}
		session := newHouseholdShareToolSession(t, conn, false, false)

		res, text := toolRPCCallTool(t, session, "list_shares", `{}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"shared_with_me":[]`)
		assert.Contains(t, text, `"shared_by_me":[]`)
	})
}

// A location-only viewer's board reads are refused as not found: the location
// share discloses nothing beyond the friend-level view.
func TestHouseholdShareTools_LocationViewerBoardReadsRefused(t *testing.T) {
	cases := []struct {
		name         string
		tool         string
		args         string
		setupChanges bool
	}{
		{name: "get_board", tool: "get_board", args: `{"board_id":3}`},
		{name: "diagnose_board", tool: "diagnose_board", args: `{"board_id":3}`},
		{name: "plan_mux_wiring", tool: "plan_mux_wiring", args: `{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`},
		{name: "list_sensor_changes", tool: "list_sensor_changes", args: `{"board_id":3}`},
		{name: "get_board_configuration", tool: "get_board_configuration", args: `{"board_id":3}`, setupChanges: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &householdShareConn{err: status.Error(codes.NotFound, "board 3 not found")}
			session := newHouseholdShareToolSession(t, conn, false, tc.setupChanges)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			assert.True(t, res.IsError, "a location-only grant must not disclose the board")
			assert.Equal(t, tc.tool+": NotFound: board 3 not found", text)
			require.NotEmpty(t, conn.calls)
			assert.NotEmpty(t, conn.calls[0].token)
		})
	}
}
