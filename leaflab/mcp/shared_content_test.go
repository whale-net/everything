package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// sharedContentRPCCalls returns the recorded API calls for one RPC name.
func sharedContentRPCCalls(conn *toolRPCConn, rpc string) []toolRPCCall {
	var out []toolRPCCall
	for _, call := range conn.calls {
		if strings.HasSuffix(call.method, "/"+rpc) {
			out = append(out, call)
		}
	}
	return out
}

// includeSharedFlag reports the include_shared value of the single call to rpc.
func includeSharedFlag(t *testing.T, conn *toolRPCConn, rpc string) bool {
	t.Helper()
	calls := sharedContentRPCCalls(conn, rpc)
	require.Len(t, calls, 1, "expected exactly one %s call", rpc)
	switch req := calls[0].req.(type) {
	case *leaflabapipb.ListBoardsWithStateRequest:
		return req.GetIncludeShared()
	case *leaflabapipb.ListSensorsRequest:
		return req.GetIncludeShared()
	case *leaflabapipb.QueryReadingsRequest:
		return req.GetIncludeShared()
	}
	t.Fatalf("unsupported request type %T for %s", calls[0].req, rpc)
	return false
}

// As a recipient of a board share, the default request covers only the
// caller's own content and says shared content was left out.
func TestSharedContent_RecipientOwnOnlyDefaultLeavesSharedOut(t *testing.T) {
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
					OwnerDisplayName: "Bob", AccessLevel: "change",
				}},
				SharedLeftOut: true,
			},
		},
		{
			name: "find_sensors", tool: "find_sensors", args: `{}`, rpc: "ListSensors",
			resp: &leaflabapipb.ListSensorsResponse{
				Sensors: []*leaflabapipb.SensorSummary{{
					SensorId: 1, SensorName: "mine-temp", BoardId: 10, BoardName: "A Board",
					SensorType: "temperature", Unit: "C", OwnerDisplayName: "Bob", AccessLevel: "change",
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
					OwnerDisplayName: "Bob", AccessLevel: "change",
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
					OwnerDisplayName: "Bob", AccessLevel: "change",
				}},
				SharedLeftOut: true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &toolRPCConn{resp: tc.resp}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			require.False(t, res.IsError, text)
			assert.False(t, includeSharedFlag(t, conn, tc.rpc), "default must ask for own content only")
			assert.Contains(t, text, `"shared_left_out":true`)
			assert.Contains(t, text, sharedLeftOutNotice)
		})
	}
}

// A recipient who owns nothing matching the request is offered the shared
// content instead of an empty answer.
func TestSharedContent_OwnNothingOffersSharedContent(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
		resp proto.Message
	}{
		{
			name: "list_boards", tool: "list_boards", args: `{}`,
			resp: &leaflabapipb.ListBoardsWithStateResponse{SharedLeftOut: true},
		},
		{
			name: "find_sensors", tool: "find_sensors", args: `{}`,
			resp: &leaflabapipb.ListSensorsResponse{SharedLeftOut: true},
		},
		{
			name: "reading_summary", tool: "reading_summary",
			args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`,
			resp: &leaflabapipb.QueryReadingsResponse{TimeZone: "UTC", SharedLeftOut: true},
		},
		{
			name: "reading_series", tool: "reading_series",
			args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`,
			resp: &leaflabapipb.QueryReadingsResponse{TimeZone: "UTC", SharedLeftOut: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &toolRPCConn{resp: tc.resp}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			require.False(t, res.IsError, text)
			assert.Contains(t, text, sharedAvailableNotice)
			assert.NotContains(t, text, sharedLeftOutNotice)
		})
	}
}

// include_shared asks the API for shared content too, and every shared row and
// the owners list name whose it is.
func TestSharedContent_IncludeSharedNamesOwners(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
		rpc  string
		resp proto.Message
	}{
		{
			name: "list_boards", tool: "list_boards", args: `{"include_shared":true}`, rpc: "ListBoardsWithState",
			resp: &leaflabapipb.ListBoardsWithStateResponse{
				Boards: []*leaflabapipb.BoardWithState{{
					BoardId: 20, DeviceId: "dev-b", BoardName: "B Board", OwnedByCaller: false,
					OwnerDisplayName: "Alice", AccessLevel: "view",
				}},
			},
		},
		{
			name: "find_sensors", tool: "find_sensors", args: `{"include_shared":true}`, rpc: "ListSensors",
			resp: &leaflabapipb.ListSensorsResponse{
				Sensors: []*leaflabapipb.SensorSummary{{
					SensorId: 2, SensorName: "theirs-hum", BoardId: 20, BoardName: "B Board",
					SensorType: "humidity", Unit: "pct", OwnerDisplayName: "Alice", AccessLevel: "view",
				}},
			},
		},
		{
			name: "reading_summary", tool: "reading_summary",
			args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC","include_shared":true}`,
			rpc:  "QueryReadings",
			resp: &leaflabapipb.QueryReadingsResponse{
				TimeZone: "UTC",
				Series: []*leaflabapipb.ReadingSeries{{
					Label: "theirs-hum", SensorId: 2, SensorType: "humidity", Unit: "pct",
					OwnerDisplayName: "Alice", AccessLevel: "view",
				}},
				Owners: []*leaflabapipb.ContentOwner{{OwnerDisplayName: "Alice", AccessLevel: "view"}},
			},
		},
		{
			name: "reading_series", tool: "reading_series",
			args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC","include_shared":true}`,
			rpc:  "QueryReadings",
			resp: &leaflabapipb.QueryReadingsResponse{
				TimeZone: "UTC",
				Series: []*leaflabapipb.ReadingSeries{{
					Label: "theirs-hum", SensorId: 2, SensorType: "humidity", Unit: "pct",
					OwnerDisplayName: "Alice", AccessLevel: "view",
				}},
				Owners: []*leaflabapipb.ContentOwner{{OwnerDisplayName: "Alice", AccessLevel: "view"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &toolRPCConn{resp: tc.resp}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			require.False(t, res.IsError, text)
			assert.True(t, includeSharedFlag(t, conn, tc.rpc), "include_shared must reach the API")
			assert.Contains(t, text, `"owner_display_name":"Alice"`)
			assert.Contains(t, text, `"access_level":"view"`)
			assert.Contains(t, text, `"owners":[{"access_level":"view","owner_display_name":"Alice"}]`)
			assert.NotContains(t, text, `"shared_left_out":true`)
		})
	}
}

func TestSharedContent_NamedSharedItemNamesOwner(t *testing.T) {
	t.Run("get_board by id", func(t *testing.T) {
		conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 20, DeviceId: "dev-b", BoardName: "B Board",
			OwnerDisplayName: "Alice", AccessLevel: "view",
		}}
		session := newToolRPCSession(t, conn, false)

		res, text := toolRPCCallTool(t, session, "get_board", `{"board_id":20}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"view"`)
	})

	t.Run("find_sensors by name", func(t *testing.T) {
		conn := &toolRPCConn{resp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{{
				SensorId: 2, SensorName: "porch temp", BoardId: 20, BoardName: "B Board",
				SensorType: "temperature", Unit: "C", OwnerDisplayName: "Alice", AccessLevel: "view",
			}},
		}}
		session := newToolRPCSession(t, conn, false)

		res, text := toolRPCCallTool(t, session, "find_sensors", `{"name_query":"porch temp","include_shared":true}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"view"`)
		calls := sharedContentRPCCalls(conn, "ListSensors")
		require.Len(t, calls, 1)
		req, ok := calls[0].req.(*leaflabapipb.ListSensorsRequest)
		require.True(t, ok)
		assert.True(t, req.GetIncludeShared())
		assert.Equal(t, "porch temp", req.GetNameQuery())
	})

	t.Run("plan_mux_wiring names the board owner", func(t *testing.T) {
		conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 20, DeviceId: "dev-b", BoardName: "B Board",
			OwnerDisplayName: "Alice", AccessLevel: "view",
		}}
		session := newToolRPCSession(t, conn, false)

		res, text := toolRPCCallTool(t, session, "plan_mux_wiring", `{"board_id":20,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"owner_display_name":"Alice"`)
		assert.Contains(t, text, `"access_level":"view"`)
	})
}

// Once a share has ended, an existing recipient credential gets the same
// refusal as an unrelated caller: no board, sensor or reading is returned.
func TestSharedContent_EndedShareRefusedWithExistingCredential(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
		rpc  string
	}{
		{
			name: "list_boards include_shared", tool: "list_boards", args: `{"include_shared":true}`,
			rpc: "ListBoardsWithState",
		},
		{
			name: "get_board", tool: "get_board", args: `{"board_id":20}`, rpc: "GetBoardDetail",
		},
		{
			name: "find_sensors include_shared", tool: "find_sensors", args: `{"include_shared":true}`,
			rpc: "ListSensors",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &toolRPCConn{err: status.Error(codes.NotFound, "board 20 not found")}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			assert.True(t, res.IsError, "an ended share must not return data")
			assert.Equal(t, tc.tool+": NotFound: board 20 not found", text)
			calls := sharedContentRPCCalls(conn, tc.rpc)
			require.Len(t, calls, 1)
			assert.NotEmpty(t, calls[0].token, "the caller's existing credential still reaches the API")
		})
	}

	t.Run("list_shares is empty after withdrawal", func(t *testing.T) {
		conn := &toolRPCConn{resp: &leaflabapipb.ListSharesResponse{}}
		session := newToolRPCSession(t, conn, false)

		res, text := toolRPCCallTool(t, session, "list_shares", `{}`)

		require.False(t, res.IsError, text)
		assert.Contains(t, text, `"shared_with_me":[]`)
		assert.Contains(t, text, `"shared_by_me":[]`)
	})
}

// The setup agent's claim caller may list shares, and its tool stays a read
// tool whose default covers only the caller's own shares.
func TestSharedContent_ListSharesIsInClaimToolAllowlist(t *testing.T) {
	assert.True(t, claimToolAllowed("list_shares"))
}
