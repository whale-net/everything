package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// validateAgentDefinition rejects max_turns <= 0 before touching the store, so the
// zero SessionServer is enough to exercise the rejection path.
func TestValidateUpdateAgent_MaxTurnsNonPositiveNamesValue(t *testing.T) {
	model := "m"
	for _, n := range []int32{0, -3} {
		srv := &SessionServer{}
		req := &pb.UpdateAgentRequest{AgentId: "ag", Model: model, MaxTurns: n,
			MaxCostUsd: 1, MaxToolIterations: 1, ToolLoadingMode: "bulk"}
		_, err := srv.validateAgentDefinition(t.Context(), req, false)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "max_turns=%d", n)
		assert.Contains(t, status.Convert(err).Message(), "max_turns must be >= 1: got ")
	}
}

// The search limit is rejected before touching the store when set outside 1..5,
// whether or not search is on.
func TestValidateUpdateAgent_WebSearchLimitOutOfRange(t *testing.T) {
	for _, on := range []bool{true, false} {
		for _, n := range []int32{-1, 0, 6} {
			req := &pb.UpdateAgentRequest{AgentId: "ag", WebSearch: on, WebSearchMaxSearches: &n}
			_, err := (&SessionServer{}).validateAgentDefinition(t.Context(), req, false)
			assert.Equal(t, codes.InvalidArgument, status.Code(err), "on=%v n=%d", on, n)
			assert.Contains(t, status.Convert(err).Message(), "web_search_max_searches")
		}
	}
}
