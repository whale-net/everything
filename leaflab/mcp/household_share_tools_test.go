package main

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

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
	conn := &toolRPCConn{resp: householdShareSavedView()}
	session := newToolRPCSession(t, conn, false)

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

// A member's find_locations covers only their own locations by default and
// says shared locations were left out.
func TestHouseholdShareTools_FindLocationsOwnOnlyDefaultLeavesSharedOut(t *testing.T) {
	conn := &toolRPCConn{resp: &leaflabapipb.GetRegionTreeResponse{SharedLeftOut: true}}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "find_locations", `{}`)

	require.False(t, res.IsError, text)
	assert.Contains(t, text, `"shared_left_out":true`)
	assert.Contains(t, text, sharedAvailableNotice)
	calls := sharedContentRPCCalls(conn, "GetRegionTree")
	require.Len(t, calls, 1)
	req, ok := calls[0].req.(*leaflabapipb.GetRegionTreeRequest)
	require.True(t, ok)
	assert.False(t, req.GetIncludeShared(), "default must ask for own locations only")
}

// include_shared asks GetRegionTree for household-shared locations and names
// the owner and access level of each row.
func TestHouseholdShareTools_FindLocationsIncludeSharedNamesOwner(t *testing.T) {
	conn := &toolRPCConn{resp: &leaflabapipb.GetRegionTreeResponse{
		Regions: []*leaflabapipb.RegionTreeNode{{
			RegionId: 9, Name: "Garden", FullPath: "Garden",
			OwnerDisplayName: "Alice", AccessLevel: "view",
		}},
	}}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "find_locations", `{"include_shared":true}`)

	require.False(t, res.IsError, text)
	assert.Contains(t, text, `"owner_display_name":"Alice"`)
	assert.Contains(t, text, `"access_level":"view"`)
	assert.Contains(t, text, `"owners":[{"access_level":"view","owner_display_name":"Alice"}]`)
	assert.NotContains(t, text, `"shared_left_out":true`)
	calls := sharedContentRPCCalls(conn, "GetRegionTree")
	require.Len(t, calls, 1)
	req, ok := calls[0].req.(*leaflabapipb.GetRegionTreeRequest)
	require.True(t, ok)
	assert.True(t, req.GetIncludeShared())
}

// A board named by id that belongs to another owner says whose it is and that
// a household member may help run it.
func TestHouseholdShareTools_NamedSharedBoardNamesOwnerAndHelpRun(t *testing.T) {
	conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{
		BoardId: 3, DeviceId: "dev-1", BoardName: "porch",
		OwnerDisplayName: "Alice", AccessLevel: "change",
	}}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "get_board", `{"board_id":3}`)

	require.False(t, res.IsError, text)
	assert.Contains(t, text, `"owner_display_name":"Alice"`)
	assert.Contains(t, text, `"access_level":"change"`)
}

// A member's write on a named shared board reaches the API with the member's
// own credential.
func TestHouseholdShareTools_MemberWriteReachesAPI(t *testing.T) {
	conn := &toolRPCConn{resp: &leaflabapipb.RenameBoardResponse{}}
	session := newToolRPCSession(t, conn, true)

	res, text := toolRPCCallTool(t, session, "rename_board", `{"board_id":3,"name":"porch"}`)

	require.False(t, res.IsError, text)
	assert.Equal(t, `{"ok":true}`, text)
	calls := sharedContentRPCCalls(conn, "RenameBoard")
	require.Len(t, calls, 1)
	assert.Equal(t, toolRPCCredential, calls[0].token, "the member's own credential reaches the API")
}

// An owner-only action is refused with the API's 'belongs to the owner'
// message, unchanged, so the agent can tell the user.
func TestHouseholdShareTools_OwnerOnlyRefusalPassesThrough(t *testing.T) {
	const refusal = "this action belongs to the owner: re-pair this board"
	conn := &toolRPCConn{err: status.Error(codes.PermissionDenied, refusal)}
	session := newToolRPCSession(t, conn, true)

	res, text := toolRPCCallTool(t, session, "create_repair_code", `{"board_id":3}`)

	assert.True(t, res.IsError, text)
	assert.Equal(t, "create_repair_code: PermissionDenied: "+refusal, text)
}

// Every write tool's description tells the agent to say whose item it is, ask
// before changing anything, and that owner-only actions are refused.
func TestHouseholdShareTools_WriteToolDescriptionsAskBeforeChange(t *testing.T) {
	handler, err := NewMCPHandler(Config{}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: "sign_in", HasChangeAccess: true}})
	require.NoError(t, err)
	listed, err := connectWriteGate(t, handler, "ll_opaque").ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)

	described := map[string]string{}
	for _, tool := range listed.Tools {
		described[tool.Name] = tool.Description
	}
	for _, tc := range toolRPCWriteCases() {
		desc := described[tc.tool]
		if desc == "" {
			continue
		}
		assert.Contains(t, desc, "ask the user before changing anything", "tool %s", tc.tool)
		assert.Contains(t, desc, "belongs to the owner", "tool %s", tc.tool)
	}
	assert.Contains(t, described["list_shares"], "Nothing here creates or changes a household or a share")
}

// A former member's existing credential gets the same not-found answer as an
// unrelated caller for a named shared board and its locations.
func TestHouseholdShareTools_FormerMemberRefusedWithExistingCredential(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
	}{
		{name: "get_board", tool: "get_board", args: `{"board_id":3}`},
		{name: "find_locations include_shared", tool: "find_locations", args: `{"include_shared":true}`},
		{name: "get_board_configuration", tool: "get_board_configuration", args: `{"board_id":3}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &toolRPCConn{err: status.Error(codes.NotFound, "item not found")}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			assert.True(t, res.IsError, "an ended household grant must not return data")
			assert.Equal(t, tc.tool+": NotFound: item not found", text)
			require.NotEmpty(t, conn.calls)
			assert.NotEmpty(t, conn.calls[0].token, "the former member's existing credential still reaches the API")
		})
	}

	t.Run("list_shares is empty after the grant ends", func(t *testing.T) {
		conn := &toolRPCConn{resp: &leaflabapipb.ListSharesResponse{}}
		session := newToolRPCSession(t, conn, false)

		res, text := toolRPCCallTool(t, session, "list_shares", `{}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"shared_with_me":[]`)
		assert.Contains(t, text, `"shared_by_me":[]`)
	})
}
