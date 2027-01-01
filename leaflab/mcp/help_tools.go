package main

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/leaflab/boards"
)

const helpStepGuidance = " Give one step and its check before the next."

// ListBoardTypesInput is the input schema for list_board_types.
type ListBoardTypesInput struct{}

// BoardTypeSummary is one supported board type and its display name.
type BoardTypeSummary struct {
	BoardType string `json:"board_type"`
	Name      string `json:"name"`
}

// ListBoardTypesOutput is the output schema for list_board_types.
type ListBoardTypesOutput struct {
	BoardTypes []BoardTypeSummary `json:"board_types"`
}

// GetBoardDescriptionInput is the input schema for get_board_description.
type GetBoardDescriptionInput struct {
	BoardType string `json:"board_type" jsonschema:"key of a supported board type from list_board_types"`
	Section   string `json:"section,omitempty" jsonschema:"identifying_features, pins, button_led, modes, flashing, provisioning, wiring or troubleshooting; omit for all"`
}

// GetBoardDescriptionOutput is the output schema for get_board_description.
type GetBoardDescriptionOutput struct {
	BoardType           string                   `json:"board_type"`
	Name                string                   `json:"name"`
	IdentifyingFeatures []string                 `json:"identifying_features,omitempty"`
	Pins                []boards.Pin             `json:"pins,omitempty"`
	ButtonLED           []boards.Entry           `json:"button_led,omitempty"`
	Modes               []boards.Entry           `json:"modes,omitempty"`
	Flashing            []boards.Entry           `json:"flashing,omitempty"`
	Provisioning        []boards.Entry           `json:"provisioning,omitempty"`
	Troubleshooting     []boards.Troubleshooting `json:"troubleshooting,omitempty"`
	Wiring              []map[string]any         `json:"wiring,omitempty"`
	WiringAnswer        string                   `json:"wiring_answer,omitempty"`
}

// TroubleshootBoardInput is the input schema for troubleshoot_board.
type TroubleshootBoardInput struct {
	BoardType string `json:"board_type" jsonschema:"key of a supported board type from list_board_types"`
	Symptom   string `json:"symptom" jsonschema:"what the user sees, in their own words"`
}

// TroubleshootBoardOutput is the output schema for troubleshoot_board.
type TroubleshootBoardOutput struct {
	BoardType string `json:"board_type"`
	Symptom   string `json:"symptom"`
	Cause     string `json:"cause"`
	NextStep  string `json:"next_step"`
}

var errHelpToolsNotImplemented = errors.New("help tools: not implemented")

// registerHelpTools registers the board-knowledge read tools that serve
// package leaflab/boards.
func registerHelpTools(srv *mcp.Server) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_board_types",
		Description: "List the supported board types with their name. Ask the user to identify the board by what is visible on it; do not assume the type." + helpStepGuidance,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ListBoardTypesInput) (*mcp.CallToolResult, ListBoardTypesOutput, error) {
		return nil, ListBoardTypesOutput{}, errHelpToolsNotImplemented
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_board_description",
		Description: "Describe one supported board type: identifying features, pins, button and LED behaviour, modes, flashing, provisioning, wiring and troubleshooting. An unsupported type is reported as unsupported with no other board's facts." + helpStepGuidance,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GetBoardDescriptionInput) (*mcp.CallToolResult, GetBoardDescriptionOutput, error) {
		return nil, GetBoardDescriptionOutput{}, errHelpToolsNotImplemented
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "troubleshoot_board",
		Description: "Look up the cause and next step for a symptom on one supported board type. An unsupported type or unknown symptom is reported as such with no other board's facts." + helpStepGuidance,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TroubleshootBoardInput) (*mcp.CallToolResult, TroubleshootBoardOutput, error) {
		return nil, TroubleshootBoardOutput{}, errHelpToolsNotImplemented
	})
}
