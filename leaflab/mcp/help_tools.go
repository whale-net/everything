package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	Section   string `json:"section,omitempty" jsonschema:"identifying_features, pins, button_led, modes, flashing, provisioning, first_reading, wiring or troubleshooting; omit for all"`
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
	FirstReading        []boards.Entry           `json:"first_reading,omitempty"`
	Troubleshooting     []boards.Troubleshooting `json:"troubleshooting,omitempty"`
	Wiring              []boards.WiringEntry     `json:"wiring,omitempty"`
	WiringAnswer        string                   `json:"wiring_answer,omitempty"`
	MuxPlanningAnswer   string                   `json:"mux_planning_answer,omitempty"`
}

// GetWiringInput is the input schema for get_wiring.
type GetWiringInput struct {
	BoardType string `json:"board_type" jsonschema:"key of a supported board type from list_board_types"`
	Part      string `json:"part" jsonschema:"sensor or part name, such as SHT31-D, BH1750, CCS811 or TCA9548A"`
}

// GetWiringOutput is the output schema for get_wiring.
type GetWiringOutput struct {
	BoardType         string              `json:"board_type"`
	Part              string              `json:"part"`
	Wiring            *boards.WiringEntry `json:"wiring,omitempty"`
	WiringAnswer      string              `json:"wiring_answer,omitempty"`
	MuxPlanningAnswer string              `json:"mux_planning_answer,omitempty"`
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

var helpSections = []string{
	"identifying_features",
	"pins",
	"button_led",
	"modes",
	"flashing",
	"provisioning",
	"first_reading",
	"wiring",
	"troubleshooting",
}

func unsupportedBoardTypeError(boardType string) error {
	return fmt.Errorf("unsupported board type %q: ask the user what is printed on the board and choose from list_board_types", boardType)
}

// registerHelpTools registers the board-knowledge read tools that serve
// package leaflab/boards from the embedded descriptions.
func registerHelpTools(srv *mcp.Server) {
	registerHelpToolsWithCatalog(srv, nil)
}

// registerHelpToolsWithCatalog registers the same tools over catalog; a nil
// catalog serves the embedded board descriptions.
func registerHelpToolsWithCatalog(srv *mcp.Server, catalog *boards.Catalog) {
	loadCatalog := func() (*boards.Catalog, error) {
		if catalog != nil {
			return catalog, nil
		}
		return boards.Default()
	}
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_board_types",
		Description: "List the supported board types with their name. Ask the user to identify the board by what is visible on it; do not assume the type." + helpStepGuidance,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ ListBoardTypesInput) (*mcp.CallToolResult, ListBoardTypesOutput, error) {
		cat, err := loadCatalog()
		if err != nil {
			return nil, ListBoardTypesOutput{}, fmt.Errorf("board information is not available: %w", err)
		}
		types := cat.ListBoardTypes()
		out := ListBoardTypesOutput{BoardTypes: make([]BoardTypeSummary, 0, len(types))}
		for _, boardType := range types {
			desc, err := cat.GetBoardDescription(boardType)
			if err != nil {
				return nil, ListBoardTypesOutput{}, err
			}
			out.BoardTypes = append(out.BoardTypes, BoardTypeSummary{
				BoardType: string(boardType),
				Name:      desc.Name,
			})
		}
		return nil, out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_board_description",
		Description: "Describe one supported board type: identifying features, pins, button and LED behaviour, modes, flashing, provisioning, first reading, wiring and troubleshooting. An unsupported type is reported as unsupported with no other board's facts." + helpStepGuidance,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GetBoardDescriptionInput) (*mcp.CallToolResult, GetBoardDescriptionOutput, error) {
		boardType := strings.TrimSpace(in.BoardType)
		if boardType == "" {
			return nil, GetBoardDescriptionOutput{}, errors.New("board_type is required: ask the user which board they have by what is visible on it")
		}
		cat, err := loadCatalog()
		if err != nil {
			return nil, GetBoardDescriptionOutput{}, fmt.Errorf("board information is not available: %w", err)
		}
		desc, err := cat.GetBoardDescription(boards.BoardType(boardType))
		if err != nil {
			if errors.Is(err, boards.ErrUnsupportedBoardType) {
				return nil, GetBoardDescriptionOutput{}, unsupportedBoardTypeError(boardType)
			}
			return nil, GetBoardDescriptionOutput{}, err
		}

		section := strings.ToLower(strings.TrimSpace(in.Section))
		section = strings.NewReplacer("/", "_", " ", "_").Replace(section)
		out := GetBoardDescriptionOutput{BoardType: string(desc.Type), Name: desc.Name}

		include := func(name string) bool { return section == "" || section == name }
		if section != "" {
			known := false
			for _, name := range helpSections {
				if section == name {
					known = true
					break
				}
			}
			if !known {
				return nil, GetBoardDescriptionOutput{}, fmt.Errorf("unknown section %q: use identifying_features, pins, button_led, modes, flashing, provisioning, first_reading, wiring or troubleshooting", in.Section)
			}
		}

		if include("identifying_features") {
			out.IdentifyingFeatures = desc.IdentifyingFeatures
		}
		if include("pins") {
			out.Pins = desc.Pins
		}
		if include("button_led") {
			out.ButtonLED = desc.ButtonLED
		}
		if include("modes") {
			out.Modes = desc.Modes
		}
		if include("flashing") {
			out.Flashing = desc.Flashing
		}
		if include("provisioning") {
			out.Provisioning = desc.Provisioning
		}
		if include("first_reading") {
			out.FirstReading = desc.FirstReading
		}
		if include("troubleshooting") {
			out.Troubleshooting = desc.Troubleshooting
		}
		if include("wiring") {
			out.Wiring, out.WiringAnswer = desc.WiringEntries()
			out.MuxPlanningAnswer = boards.MuxPlanningAnswer
		}
		return nil, out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_wiring",
		Description: "Give the pin-by-pin wiring table for one part on a supported board type: unplug first, supply voltage, each sensor pin and its board pin, I2C address and address-select pin, pull-ups, and chip-specific pins. A part with no entry says LeafLab has no wiring for this and assigns no pins; a multiplexer layout request is sent to plan_mux_wiring, and refused as cannot yet plan one with no layout proposed when that tool is not available." + helpStepGuidance,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GetWiringInput) (*mcp.CallToolResult, GetWiringOutput, error) {
		boardType := strings.TrimSpace(in.BoardType)
		if boardType == "" {
			return nil, GetWiringOutput{}, errors.New("board_type is required: ask the user which board they have by what is visible on it")
		}
		part := strings.TrimSpace(in.Part)
		if part == "" {
			return nil, GetWiringOutput{}, errors.New("part is required: ask the user which sensor or part they want to wire")
		}
		cat, err := loadCatalog()
		if err != nil {
			return nil, GetWiringOutput{}, fmt.Errorf("board information is not available: %w", err)
		}
		desc, err := cat.GetBoardDescription(boards.BoardType(boardType))
		if err != nil {
			if errors.Is(err, boards.ErrUnsupportedBoardType) {
				return nil, GetWiringOutput{}, unsupportedBoardTypeError(boardType)
			}
			return nil, GetWiringOutput{}, err
		}
		out := GetWiringOutput{BoardType: string(desc.Type), Part: part}
		if boards.IsMuxLayoutRequest(part) {
			out.MuxPlanningAnswer = boards.MuxPlanningAnswer
			return nil, out, nil
		}
		entry, err := cat.Wiring(desc.Type, part)
		if err != nil {
			switch {
			case errors.Is(err, boards.ErrNoWiring):
				out.WiringAnswer = boards.NoWiringAnswer
				return nil, out, nil
			case errors.Is(err, boards.ErrUnsupportedBoardType):
				return nil, GetWiringOutput{}, unsupportedBoardTypeError(boardType)
			default:
				return nil, GetWiringOutput{}, err
			}
		}
		out.Part = entry.Part
		out.Wiring = &entry
		return nil, out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "troubleshoot_board",
		Description: "Look up the cause and next step for a symptom on one supported board type. An unsupported type or unknown symptom is reported as such with no other board's facts." + helpStepGuidance,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TroubleshootBoardInput) (*mcp.CallToolResult, TroubleshootBoardOutput, error) {
		boardType := strings.TrimSpace(in.BoardType)
		if boardType == "" {
			return nil, TroubleshootBoardOutput{}, errors.New("board_type is required: ask the user which board they have by what is visible on it")
		}
		symptom := strings.TrimSpace(in.Symptom)
		if symptom == "" {
			return nil, TroubleshootBoardOutput{}, errors.New("symptom is required: ask the user what they see and what the board's setup page shows")
		}
		cat, err := loadCatalog()
		if err != nil {
			return nil, TroubleshootBoardOutput{}, fmt.Errorf("board information is not available: %w", err)
		}
		entry, err := cat.TroubleshootBoard(boards.BoardType(boardType), symptom)
		if err != nil {
			switch {
			case errors.Is(err, boards.ErrUnsupportedBoardType):
				return nil, TroubleshootBoardOutput{}, unsupportedBoardTypeError(boardType)
			case errors.Is(err, boards.ErrSymptomNotFound):
				return nil, TroubleshootBoardOutput{}, fmt.Errorf("no troubleshooting entry for symptom %q on board type %q: ask the user to read the last connection and enrolment results on the board's setup page", symptom, boardType)
			default:
				return nil, TroubleshootBoardOutput{}, err
			}
		}
		return nil, TroubleshootBoardOutput{
			BoardType: boardType,
			Symptom:   entry.Symptom,
			Cause:     entry.Cause,
			NextStep:  entry.NextStep,
		}, nil
	})
}
