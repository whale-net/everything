package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/boards"
)

// Setup-change tool names. They are offered to a claim caller only when
// LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED is on (see ENV.md).
const (
	toolGetBoardConfiguration = "get_board_configuration"
	toolProposeBoardChange    = "propose_board_change"
	toolGetBoardChangeStatus  = "get_board_change_status"
)

// setupChangeOfferedChanges lists, in plain language, the changes the setup
// agent can propose for a board.
var setupChangeOfferedChanges = []string{
	"Rename the board.",
	"Rename a sensor.",
	"Set or clear the board's location.",
	"Move a sensor to a location.",
	"Add a sensor chip.",
	"Move a chip to a different I2C address or multiplexer position.",
	"Retire a sensor; its past readings are kept.",
}

// setupChangeKinds names every accepted propose_board_change kind.
var setupChangeKinds = []string{
	"rename_board",
	"rename_sensor",
	"set_board_location",
	"place_sensor",
	"add_sensor_chip",
	"rewire_chip",
	"retire_sensor",
}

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
func registerSetupChangeTools(srv *mcp.Server, client LeafLabMCPClient) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{
		Name: toolGetBoardConfiguration,
		Description: "Describe a board you own, or a board shared with your household that you help run: its name, location, sensors with chip, address, multiplexer position and location, " +
			"the changes the setup agent can propose, and the settings that can only be changed on the board itself. " +
			"A board you cannot see is reported as not found. " + ownershipScopeNote,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GetBoardConfigurationInput) (*mcp.CallToolResult, GetBoardConfigurationOutput, error) {
		var zero GetBoardConfigurationOutput
		ctx, err := credentialContext(ctx)
		if err != nil {
			return nil, zero, err
		}
		out, err := getBoardConfiguration(ctx, client, in.BoardID)
		if err != nil {
			return nil, zero, apiError(toolGetBoardConfiguration, err)
		}
		return nil, out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name: toolProposeBoardChange,
		Description: "Propose one configuration change to a board you own or a shared board you help run. Nothing is applied: the board's owner must approve this specific change on the LeafLab page returned. " +
			"The owner's setting allowing setup-agent changes is checked by LeafLab, the change is recorded under the user it was proposed for, and the refusal says where to allow it. " + ownershipScopeNote + " " + writeScopeNote,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProposeBoardChangeInput) (*mcp.CallToolResult, ProposeBoardChangeOutput, error) {
		var zero ProposeBoardChangeOutput
		ctx, err := credentialContext(ctx)
		if err != nil {
			return nil, zero, err
		}
		req, err := buildProposeSetupChangeRequest(in)
		if err != nil {
			return nil, zero, fmt.Errorf("%s: %w", toolProposeBoardChange, err)
		}
		resp, err := client.ProposeSetupChange(ctx, req)
		if err != nil {
			return nil, zero, apiError(toolProposeBoardChange, err)
		}
		proposalID := resp.GetProposal().GetProposalId()
		if proposalID == 0 {
			return nil, zero, fmt.Errorf("%s: LeafLab returned no proposal", toolProposeBoardChange)
		}
		return nil, ProposeBoardChangeOutput{
			ProposalID:  proposalID,
			ApprovalURL: resp.GetApprovalUrl(),
		}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name: toolGetBoardChangeStatus,
		Description: "Report what became of a proposed board change: awaiting approval, applied, still waiting on the board, or refused with LeafLab's reason. " +
			"A pending change is never reported as done. " + ownershipScopeNote,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GetBoardChangeStatusInput) (*mcp.CallToolResult, GetBoardChangeStatusOutput, error) {
		var zero GetBoardChangeStatusOutput
		ctx, err := credentialContext(ctx)
		if err != nil {
			return nil, zero, err
		}
		resp, err := client.GetSetupChangeProposal(ctx, &leaflabapipb.GetSetupChangeProposalRequest{ProposalId: in.ProposalID})
		if err != nil {
			return nil, zero, apiError(toolGetBoardChangeStatus, err)
		}
		status, reason, err := boardChangeStatus(resp.GetProposal())
		if err != nil {
			return nil, zero, fmt.Errorf("%s: %w", toolGetBoardChangeStatus, err)
		}
		return nil, GetBoardChangeStatusOutput{
			ProposalID:    in.ProposalID,
			Status:        status,
			RefusalReason: reason,
		}, nil
	})
}

func getBoardConfiguration(ctx context.Context, client LeafLabMCPClient, boardID int64) (GetBoardConfigurationOutput, error) {
	detail, err := client.GetBoardDetail(ctx, &leaflabapipb.GetBoardDetailRequest{BoardId: boardID})
	if err != nil {
		return GetBoardConfigurationOutput{}, err
	}
	boardOnly, err := boardOnlySettings()
	if err != nil {
		return GetBoardConfigurationOutput{}, err
	}
	out := GetBoardConfigurationOutput{
		BoardID:           detail.GetBoardId(),
		Name:              detail.GetBoardName(),
		Location:          detail.GetRecordedRegionName(),
		Sensors:           make([]BoardConfigurationSensor, 0, len(detail.GetSensors())),
		OfferedChanges:    append([]string(nil), setupChangeOfferedChanges...),
		BoardOnlySettings: boardOnly,
	}
	for _, s := range detail.GetSensors() {
		out.Sensors = append(out.Sensors, BoardConfigurationSensor{
			SensorID:   s.GetSensorId(),
			Name:       s.GetSensorName(),
			ChipType:   chipTypeName(s.GetChipType()),
			I2CAddress: s.I2CAddress,
			MuxPath:    muxItems(s.GetMuxPath()),
			Location:   s.GetRegionName(),
		})
	}
	return out, nil
}

// boardOnlySettings gathers the settings that can only be changed on the board
// itself from the loaded board descriptions. LeafLab records no board type, so
// the settings are the union over every supported board type, deduplicated.
func boardOnlySettings() ([]string, error) {
	cat, err := boards.Default()
	if err != nil {
		return nil, fmt.Errorf("board information is not available: %w", err)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, boardType := range cat.ListBoardTypes() {
		desc, err := cat.GetBoardDescription(boardType)
		if err != nil {
			return nil, err
		}
		for _, setting := range desc.BoardOnlySettings {
			if seen[setting] {
				continue
			}
			seen[setting] = true
			out = append(out, setting)
		}
	}
	return out, nil
}

func buildProposeSetupChangeRequest(in ProposeBoardChangeInput) (*leaflabapipb.ProposeSetupChangeRequest, error) {
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		return nil, fmt.Errorf("kind is required: use one of %s", strings.Join(setupChangeKinds, ", "))
	}
	if extra := otherProposeChangeFields(in, kind); extra != "" {
		return nil, fmt.Errorf("kind %q must carry only its own change, got %s", kind, extra)
	}

	req := &leaflabapipb.ProposeSetupChangeRequest{}
	switch kind {
	case "rename_board":
		if in.RenameBoard == nil {
			return nil, errors.New("kind rename_board requires the rename_board fields")
		}
		req.Change = &leaflabapipb.ProposeSetupChangeRequest_RenameBoard{
			RenameBoard: &leaflabapipb.RenameBoardRequest{
				BoardId: in.RenameBoard.BoardID,
				Name:    in.RenameBoard.Name,
			},
		}
	case "rename_sensor":
		if in.RenameSensor == nil {
			return nil, errors.New("kind rename_sensor requires the rename_sensor fields")
		}
		req.Change = &leaflabapipb.ProposeSetupChangeRequest_RenameSensor{
			RenameSensor: &leaflabapipb.RenameSensorRequest{
				SensorId:        in.RenameSensor.SensorID,
				Name:            in.RenameSensor.Name,
				RetireSensorIds: in.RenameSensor.RetireSensorIDs,
			},
		}
	case "set_board_location":
		if in.SetBoardLocation == nil {
			return nil, errors.New("kind set_board_location requires the set_board_location fields")
		}
		req.Change = &leaflabapipb.ProposeSetupChangeRequest_SetBoardLocation{
			SetBoardLocation: &leaflabapipb.SetBoardRegionRequest{
				BoardId:  in.SetBoardLocation.BoardID,
				RegionId: in.SetBoardLocation.RegionID,
			},
		}
	case "place_sensor":
		if in.PlaceSensor == nil {
			return nil, errors.New("kind place_sensor requires the place_sensor fields")
		}
		req.Change = &leaflabapipb.ProposeSetupChangeRequest_PlaceSensor{
			PlaceSensor: &leaflabapipb.PlaceSensorRequest{
				SensorId: in.PlaceSensor.SensorID,
				RegionId: in.PlaceSensor.RegionID,
			},
		}
	case "add_sensor_chip":
		if in.AddSensorChip == nil {
			return nil, errors.New("kind add_sensor_chip requires the add_sensor_chip fields")
		}
		chip, err := parseChipType(in.AddSensorChip.ChipType)
		if err != nil {
			return nil, err
		}
		add := &leaflabapipb.AddSensorChipRequest{
			BoardId:         in.AddSensorChip.BoardID,
			ChipType:        chip,
			I2CAddress:      in.AddSensorChip.I2CAddress,
			Mux:             muxHop(in.AddSensorChip.Mux),
			RetireSensorIds: in.AddSensorChip.RetireSensorIDs,
		}
		for _, s := range in.AddSensorChip.Sensors {
			sensorType, err := parseSensorType(s.SensorType)
			if err != nil {
				return nil, err
			}
			add.Sensors = append(add.Sensors, &leaflabapipb.ChipSensorName{SensorType: sensorType, Name: s.Name})
		}
		req.Change = &leaflabapipb.ProposeSetupChangeRequest_AddSensorChip{AddSensorChip: add}
	case "rewire_chip":
		if in.RewireChip == nil {
			return nil, errors.New("kind rewire_chip requires the rewire_chip fields")
		}
		req.Change = &leaflabapipb.ProposeSetupChangeRequest_RewireChip{
			RewireChip: &leaflabapipb.RewireChipRequest{
				SensorId:        in.RewireChip.SensorID,
				I2CAddress:      in.RewireChip.I2CAddress,
				Mux:             muxHop(in.RewireChip.Mux),
				RetireSensorIds: in.RewireChip.RetireSensorIDs,
			},
		}
	case "retire_sensor":
		if in.RetireSensor == nil {
			return nil, errors.New("kind retire_sensor requires the retire_sensor fields")
		}
		req.Change = &leaflabapipb.ProposeSetupChangeRequest_RetireSensor{
			RetireSensor: &leaflabapipb.RetireSensorRequest{SensorId: in.RetireSensor.SensorID},
		}
	default:
		return nil, fmt.Errorf("unknown kind %q: use one of %s", in.Kind, strings.Join(setupChangeKinds, ", "))
	}
	return req, nil
}

// otherProposeChangeFields names any change field set besides the one kind
// selects, so a stray second change is refused rather than silently ignored.
func otherProposeChangeFields(in ProposeBoardChangeInput, kind string) string {
	var extra []string
	add := func(name string, present bool) {
		if present && name != kind {
			extra = append(extra, name)
		}
	}
	add("rename_board", in.RenameBoard != nil)
	add("rename_sensor", in.RenameSensor != nil)
	add("set_board_location", in.SetBoardLocation != nil)
	add("place_sensor", in.PlaceSensor != nil)
	add("add_sensor_chip", in.AddSensorChip != nil)
	add("rewire_chip", in.RewireChip != nil)
	add("retire_sensor", in.RetireSensor != nil)
	return strings.Join(extra, ", ")
}

// boardChangeStatus maps one stored proposal to the reported status. A change
// is never reported applied while it is still awaiting approval or waiting on
// the board.
func boardChangeStatus(p *leaflabapipb.SetupChangeProposal) (status, refusalReason string, err error) {
	if p == nil {
		return "", "", errors.New("LeafLab returned no proposal")
	}
	switch p.GetState() {
	case leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING:
		return "awaiting_approval", "", nil
	case leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED:
		return "refused", "the owner declined this change", nil
	case leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED:
		return "refused", proposalRefusalReason(p), nil
	case leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED:
		switch p.GetOutcome() {
		case leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED:
			return "applied", "", nil
		case leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED:
			return "refused", proposalRefusalReason(p), nil
		default:
			return "waiting_on_board", "", nil
		}
	default:
		return "", "", fmt.Errorf("proposal %d has no known state", p.GetProposalId())
	}
}

// proposalRefusalReason is LeafLab's refusal reason, or a plain fallback when
// none was recorded.
func proposalRefusalReason(p *leaflabapipb.SetupChangeProposal) string {
	if reason := strings.TrimSpace(p.GetRefusalReason()); reason != "" {
		return reason
	}
	return "LeafLab refused this change"
}
