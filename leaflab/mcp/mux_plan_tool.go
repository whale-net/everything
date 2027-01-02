package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/boards"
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
	BoardID          int64          `json:"board_id"`
	BoardType        string         `json:"board_type"`
	Plan             muxplan.Layout `json:"plan"`
	OwnerDisplayName string         `json:"owner_display_name,omitempty"`
	AccessLevel      string         `json:"access_level,omitempty"`
}

// registerMuxPlanTools registers the multiplexer wiring planning read tool.
func registerMuxPlanTools(srv *mcp.Server, client LeafLabMCPClient) {
	addOwnerReadTool(srv, "plan_mux_wiring",
		"Plan multiplexer wiring for parts to add around one of your boards or a board shared with your household (naming its owner and your access): the multiplexer's connections and address, a channel or the main bus for every sensor with no two reachable together sharing an address, the mux position to configure, any sensor that would move or be retired and what happens to its reading history, and why a set cannot be fitted. Says to unplug first. A part with no wiring entry gets no pin assignments. "+helpStepGuidance+" "+ownershipScopeNote,
		func(ctx context.Context, in PlanMuxWiringInput) (PlanMuxWiringOutput, error) {
			if in.BoardID == 0 {
				return PlanMuxWiringOutput{}, errors.New("board_id is required: ask the user which of their boards they mean")
			}
			boardType := strings.TrimSpace(in.BoardType)
			if boardType == "" {
				return PlanMuxWiringOutput{}, errors.New("board_type is required: ask the user which board they have by what is visible on it")
			}
			if len(in.Parts) == 0 {
				return PlanMuxWiringOutput{}, errors.New("parts is required: ask the user which sensors they want to add")
			}
			requested := make([]muxplan.RequestedPart, 0, len(in.Parts))
			for _, raw := range in.Parts {
				name := strings.TrimSpace(raw)
				if name == "" {
					return PlanMuxWiringOutput{}, errors.New("each part needs a name: ask the user which sensor or part they want to add")
				}
				requested = append(requested, muxplan.RequestedPart{Part: name})
			}

			cat, err := boards.Default()
			if err != nil {
				return PlanMuxWiringOutput{}, fmt.Errorf("board information is not available: %w", err)
			}
			desc, err := cat.GetBoardDescription(boards.BoardType(boardType))
			if err != nil {
				if errors.Is(err, boards.ErrUnsupportedBoardType) {
					return PlanMuxWiringOutput{}, unsupportedBoardTypeError(boardType)
				}
				return PlanMuxWiringOutput{}, err
			}

			detail, err := client.GetBoardDetail(ctx, &leaflabapipb.GetBoardDetailRequest{BoardId: in.BoardID})
			if err != nil {
				return PlanMuxWiringOutput{}, err
			}
			current := make([]muxplan.Sensor, 0, len(detail.GetSensors()))
			for _, s := range detail.GetSensors() {
				sensor := muxplan.Sensor{
					SensorID:   s.GetSensorId(),
					Name:       s.GetSensorName(),
					ChipType:   chipTypeName(s.GetChipType()),
					I2CAddress: s.I2CAddress,
					State:      sensorStateName(s.GetState()),
					Disabled:   s.GetDisabled(),
				}
				for _, hop := range s.GetMuxPath() {
					sensor.MuxPath = append(sensor.MuxPath, muxplan.MuxHop{
						MuxAddress: hop.GetMuxAddress(),
						MuxChannel: hop.GetMuxChannel(),
					})
				}
				current = append(current, sensor)
			}

			layout, err := muxplan.Plan(current, requested, desc.Wiring)
			if err != nil {
				return PlanMuxWiringOutput{}, err
			}
			return PlanMuxWiringOutput{
				BoardID:          in.BoardID,
				BoardType:        string(desc.Type),
				Plan:             layout,
				OwnerDisplayName: detail.GetOwnerDisplayName(),
				AccessLevel:      detail.GetAccessLevel(),
			}, nil
		})
}
