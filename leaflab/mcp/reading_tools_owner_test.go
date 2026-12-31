package main

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

)

// readingToolsOwnerCases are the four reading tools that pass the caller's
// token straight through to leaflab-api, so the API's owner filtering decides
// what they see.
func readingToolsOwnerCases() []struct{ tool, args string } {
	return []struct{ tool, args string }{
		{tool: "find_locations", args: `{}`},
		{tool: "find_sensors", args: `{}`},
		{tool: "reading_summary", args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`},
		{tool: "reading_series", args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`},
	}
}

// An agent-grant sign-in's exchanged grant token is the one that reaches the
// API for every reading tool, never the raw agent credential.
func TestReadingToolsOwner_AgentGrantTokenReachesAPI(t *testing.T) {
	for _, tc := range readingToolsOwnerCases() {
		t.Run(tc.tool, func(t *testing.T) {
			conn := &toolRPCConn{}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			require.False(t, res.IsError, text)
			require.NotEmpty(t, conn.calls)
			for _, call := range conn.calls {
				assert.Equal(t, "grant-jwt", call.token, "method %s", call.method)
				assert.NotEqual(t, toolRPCCredential, call.token)
			}
		})
	}
}

// A NotFound from the API (a region, sensor or board the caller does not own)
// surfaces as a not-found tool error that names the tool and the API's message.
func TestReadingToolsOwner_NotFoundSurfacesAsNotFound(t *testing.T) {
	for _, tc := range readingToolsOwnerCases() {
		t.Run(tc.tool, func(t *testing.T) {
			conn := &toolRPCConn{err: status.Error(codes.NotFound, "region 42 not found")}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			assert.True(t, res.IsError)
			assert.Equal(t, tc.tool+": NotFound: region 42 not found", text)
			assert.True(t, slices.ContainsFunc(conn.calls, func(c toolRPCCall) bool {
				return c.token == "grant-jwt"
			}))
		})
	}
}
