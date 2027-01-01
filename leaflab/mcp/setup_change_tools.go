package main

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Setup-change tool names. They are offered to a claim caller only when
// LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED is on (see ENV.md).
const (
	toolGetBoardConfiguration = "get_board_configuration"
	toolProposeBoardChange    = "propose_board_change"
	toolGetBoardChangeStatus  = "get_board_change_status"
)

// GetBoardConfigurationInput is the input schema for get_board_configuration.
type GetBoardConfigurationInput struct {
	BoardID int64 `json:"board_id"`
}

// BoardConfigurationSensor is one sensor as shown before a change is proposed.
type BoardConfigurationSensor struct {
	SensorID   int64        `json:"sensor_id"`
	Name       string       `json:"name"`
	ChipType   string       `json:"chip_type,omitempty"`
	I2CAddress *uint32      `json:"i2c_address,omitempty"`
	MuxPath    []MuxHopItem `json:"mux_path,omitempty"`
	Location   string       `json:"location,omitempty"`
}

// GetBoardConfigurationOutput is the output schema for get_board_configuration.
type GetBoardConfigurationOutput struct {
	BoardID           int64                      `json:"board_id"`
	Name              string                     `json:"name,omitempty"`
	Location          string                     `json:"location,omitempty"`
	Sensors           []BoardConfigurationSensor `json:"sensors"`
	OfferedChanges    []string                   `json:"offered_changes"`
	BoardOnlySettings []string                   `json:"board_only_settings"`
}

// ProposeBoardChangeInput is the input schema for propose_board_change.
// Exactly one change field matches kind.
type ProposeBoardChangeInput struct {
	Kind             string               `json:"kind" jsonschema:"rename_board, rename_sensor, set_board_location, place_sensor, add_sensor_chip, rewire_chip or retire_sensor"`
	RenameBoard      *RenameBoardInput    `json:"rename_board,omitempty"`
	RenameSensor     *RenameSensorInput   `json:"rename_sensor,omitempty"`
	SetBoardLocation *SetBoardRegionInput `json:"set_board_location,omitempty"`
	PlaceSensor      *PlaceSensorInput    `json:"place_sensor,omitempty"`
	AddSensorChip    *AddSensorChipInput  `json:"add_sensor_chip,omitempty"`
	RewireChip       *RewireChipInput     `json:"rewire_chip,omitempty"`
	RetireSensor     *RetireSensorInput   `json:"retire_sensor,omitempty"`
}

// ProposeBoardChangeOutput is the output schema for propose_board_change.
// Nothing is applied until the owner approves it on the LeafLab page.
type ProposeBoardChangeOutput struct {
	ProposalID  int64  `json:"proposal_id"`
	ApprovalURL string `json:"approval_url" jsonschema:"LeafLab page where the owner approves or declines the change"`
}

// GetBoardChangeStatusInput is the input schema for get_board_change_status.
type GetBoardChangeStatusInput struct {
	ProposalID int64 `json:"proposal_id"`
}

// GetBoardChangeStatusOutput is the output schema for get_board_change_status.
type GetBoardChangeStatusOutput struct {
	ProposalID    int64  `json:"proposal_id"`
	Status        string `json:"status" jsonschema:"awaiting_approval, applied, waiting_on_board or refused"`
	RefusalReason string `json:"refusal_reason,omitempty"`
}

// registerSetupChangeTools registers the approval-gated setup-change tools.
// Only the proposal tools are added; the direct write tools stay unavailable
// to claim callers.
func registerSetupChangeTools(srv *mcp.Server, _ LeafLabMCPClient) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolGetBoardConfiguration,
		Description: "Describe a board you own: its name, location, sensors with chip, address, multiplexer position and location, the changes the setup agent can propose, and the settings that can only be changed on the board itself.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, GetBoardConfigurationInput) (*mcp.CallToolResult, GetBoardConfigurationOutput, error) {
		return nil, GetBoardConfigurationOutput{}, errors.New("get_board_configuration is not implemented yet")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolProposeBoardChange,
		Description: "Propose one configuration change to a board you own. Nothing is applied: the owner must approve this specific change on the LeafLab page returned.",
	}, func(context.Context, *mcp.CallToolRequest, ProposeBoardChangeInput) (*mcp.CallToolResult, ProposeBoardChangeOutput, error) {
		return nil, ProposeBoardChangeOutput{}, errors.New("propose_board_change is not implemented yet")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolGetBoardChangeStatus,
		Description: "Report what became of a proposed board change: awaiting approval, applied, still waiting on the board, or refused with LeafLab's reason. A pending change is never reported as done.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, GetBoardChangeStatusInput) (*mcp.CallToolResult, GetBoardChangeStatusOutput, error) {
		return nil, GetBoardChangeStatusOutput{}, errors.New("get_board_change_status is not implemented yet")
	})
}
