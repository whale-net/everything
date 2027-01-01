package main

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/leaflab/muxplan"
)

// PlanMuxWiringInput is the input schema for plan_mux_wiring.
type PlanMuxWiringInput struct {
	BoardID   int64    `json:"board_id"`
	BoardType string   `json:"board_type" jsonschema:"key of a supported board type from list_board_types"`
	Parts     []string `json:"parts" jsonschema:"sensor or part names to add, such as SHT31-D and BH1750"`
}

// PlanMuxWiringOutput is the output schema for plan_mux_wiring.
type PlanMuxWiringOutput struct {
	BoardID   int64          `json:"board_id"`
	BoardType string         `json:"board_type"`
	Plan      muxplan.Layout `json:"plan"`
}

var errPlanMuxWiringNotImplemented = errors.New("plan_mux_wiring: not implemented")

// registerMuxPlanTools registers the multiplexer wiring planning read tool.
func registerMuxPlanTools(srv *mcp.Server, client LeafLabMCPClient) {
	addOwnerReadTool(srv, "plan_mux_wiring",
		"Plan multiplexer wiring for parts to add around one of your boards: the multiplexer's connections and address, a channel or the main bus for every sensor with no two reachable together sharing an address, the mux position to configure, any sensor that would move or be retired and what happens to its reading history, and why a set cannot be fitted. Says to unplug first. A part with no wiring entry gets no pin assignments. "+helpStepGuidance+" "+ownershipScopeNote,
		func(ctx context.Context, in PlanMuxWiringInput) (PlanMuxWiringOutput, error) {
			return PlanMuxWiringOutput{}, errPlanMuxWiringNotImplemented
		})
}
