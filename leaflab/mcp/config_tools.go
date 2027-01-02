package main

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// retireHelp describes retire_sensor_ids on every tool that takes it.
const retireHelp = " If it is refused for retiring sensors, resubmit with those ids in retire_sensor_ids."

// DoneOutput is the output of a change with nothing to report back.
type DoneOutput struct {
	OK bool `json:"ok"`
}

// SensorConfigInput is one sensor entry of a config push.
type SensorConfigInput struct {
	Mux            []MuxHopItem `json:"mux,omitempty" jsonschema:"multiplexer path, outermost first; empty is the root bus"`
	I2CAddress     uint32       `json:"i2c_address,omitempty" jsonschema:"I2C address as a number (0x44 is 68)"`
	Name           string       `json:"name,omitempty"`
	Enabled        *bool        `json:"enabled,omitempty"`
	PollIntervalMs uint32       `json:"poll_interval_ms,omitempty"`
	SensorType     string       `json:"sensor_type,omitempty"`
	ChipType       string       `json:"chip_type,omitempty"`
	RegionID       uint32       `json:"region_id,omitempty"`
}

// IdentifiedSensorInput is a sensor override aimed at one existing sensor.
type IdentifiedSensorInput struct {
	SensorID int64             `json:"sensor_id"`
	Config   SensorConfigInput `json:"config"`
}

// PushDeviceConfigInput is the input schema for push_device_config.
type PushDeviceConfigInput struct {
	DeviceID          string                  `json:"device_id"`
	Sensors           []SensorConfigInput     `json:"sensors,omitempty"`
	IdentifiedSensors []IdentifiedSensorInput `json:"identified_sensors,omitempty"`
	RetireSensorIDs   []int64                 `json:"retire_sensor_ids,omitempty"`
}

// PushDeviceConfigOutput is the output schema for push_device_config.
type PushDeviceConfigOutput struct {
	Version uint64 `json:"version"`
}

// ChipSensorInput names one measurement of an added chip.
type ChipSensorInput struct {
	SensorType string `json:"sensor_type" jsonschema:"a measurement the chip provides, from list_chip_types"`
	Name       string `json:"name"`
}

// AddSensorChipInput is the input schema for add_sensor_chip.
type AddSensorChipInput struct {
	BoardID         int64             `json:"board_id"`
	ChipType        string            `json:"chip_type" jsonschema:"a chip from list_chip_types"`
	I2CAddress      uint32            `json:"i2c_address" jsonschema:"one of the chip's addresses, as a number (0x44 is 68)"`
	Mux             *MuxHopItem       `json:"mux,omitempty" jsonschema:"omit for the root bus"`
	Sensors         []ChipSensorInput `json:"sensors"`
	RetireSensorIDs []int64           `json:"retire_sensor_ids,omitempty"`
}

// RewireChipInput is the input schema for rewire_chip.
type RewireChipInput struct {
	SensorID        int64       `json:"sensor_id" jsonschema:"any sensor on the chip to move"`
	I2CAddress      uint32      `json:"i2c_address" jsonschema:"the chip's address after the change, as a number"`
	Mux             *MuxHopItem `json:"mux,omitempty" jsonschema:"omit for the root bus"`
	RetireSensorIDs []int64     `json:"retire_sensor_ids,omitempty"`
}

// SensorChangeSubmittedOutput identifies a submitted change.
type SensorChangeSubmittedOutput struct {
	ChangeID int64 `json:"change_id" jsonschema:"read its status with get_sensor_change"`
}

// RenameBoardInput is the input schema for rename_board.
type RenameBoardInput struct {
	BoardID int64  `json:"board_id"`
	Name    string `json:"name"`
}

// RenameSensorInput is the input schema for rename_sensor.
type RenameSensorInput struct {
	SensorID        int64   `json:"sensor_id"`
	Name            string  `json:"name"`
	RetireSensorIDs []int64 `json:"retire_sensor_ids,omitempty"`
}

// RetireSensorInput is the input schema for retire_sensor.
type RetireSensorInput struct {
	SensorID int64 `json:"sensor_id"`
}

// PlaceSensorInput is the input schema for place_sensor.
type PlaceSensorInput struct {
	SensorID int64 `json:"sensor_id"`
	RegionID int64 `json:"region_id" jsonschema:"a location id from find_locations"`
}

// SetBoardRegionInput is the input schema for set_board_region.
type SetBoardRegionInput struct {
	BoardID  int64  `json:"board_id"`
	RegionID *int64 `json:"region_id,omitempty" jsonschema:"a location id; omit to clear the board's location"`
}

// BoardSensorPlacementItem is where one of a board's sensors is placed.
type BoardSensorPlacementItem struct {
	SensorID   int64  `json:"sensor_id"`
	SensorName string `json:"sensor_name"`
	RegionID   *int64 `json:"region_id,omitempty"`
	RegionName string `json:"region_name,omitempty"`
}

// SetBoardRegionOutput is the output schema for set_board_region.
type SetBoardRegionOutput struct {
	BoardID    int64                      `json:"board_id"`
	RegionID   *int64                     `json:"region_id,omitempty"`
	RegionName string                     `json:"region_name,omitempty"`
	Sensors    []BoardSensorPlacementItem `json:"sensors"`
}

// CreateLocationInput is the input schema for create_location.
type CreateLocationInput struct {
	Name           string `json:"name"`
	ParentRegionID int64  `json:"parent_region_id,omitempty" jsonschema:"omit for a top-level location"`
}

// CreateLocationOutput is the output schema for create_location.
type CreateLocationOutput struct {
	RegionID int64 `json:"region_id"`
}

// RenameLocationInput is the input schema for rename_location.
type RenameLocationInput struct {
	RegionID int64  `json:"region_id"`
	Name     string `json:"name"`
}

// MoveLocationInput is the input schema for move_location.
type MoveLocationInput struct {
	RegionID       int64 `json:"region_id"`
	ParentRegionID int64 `json:"parent_region_id,omitempty" jsonschema:"omit to make it top-level"`
}

// EnrolmentCodeOutput carries a one-time code. It must never be logged or
// recorded on a span.
type EnrolmentCodeOutput struct {
	Code      string `json:"code" jsonschema:"one-time code, shown only in this result"`
	CodeID    int64  `json:"code_id" jsonschema:"read its status with get_enrolment_code_status"`
	ExpiresAt string `json:"expires_at"`
}

// CreateEnrolmentCodeInput is the input schema for create_enrolment_code.
type CreateEnrolmentCodeInput struct{}

// CreateRepairCodeInput is the input schema for create_repair_code.
type CreateRepairCodeInput struct {
	BoardID int64 `json:"board_id"`
}

// addConfigTool registers a gated tool that makes one leaflab-api change.
func addConfigTool[In, Out any](srv *mcp.Server, name, rpc, description string, call func(context.Context, In) (Out, error)) {
	AddWriteTool(srv, &mcp.Tool{Name: name, Description: description + " " + writeScopeNote},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			out, err := call(ctx, in)
			if err != nil {
				var zero Out
				return nil, zero, apiError(name, err)
			}
			return nil, out, nil
		}, apiMethodPrefix+rpc)
}

// registerConfigTools adds one tool per board, sensor and location
// configuration RPC. leaflab-api does all validation and authorization.
func registerConfigTools(srv *mcp.Server, client LeafLabMCPClient) {
	addConfigTool(srv, "push_device_config", "PushDeviceConfig",
		"Push sensor overrides to a board you own or a shared board you help run. Unlisted sensors are kept."+retireHelp,
		func(ctx context.Context, in PushDeviceConfigInput) (PushDeviceConfigOutput, error) {
			req := &leaflabapipb.PushDeviceConfigRequest{DeviceId: in.DeviceID, RetireSensorIds: in.RetireSensorIDs}
			for _, s := range in.Sensors {
				cfg, err := sensorConfig(s)
				if err != nil {
					return PushDeviceConfigOutput{}, err
				}
				req.Sensors = append(req.Sensors, cfg)
			}
			for _, s := range in.IdentifiedSensors {
				cfg, err := sensorConfig(s.Config)
				if err != nil {
					return PushDeviceConfigOutput{}, err
				}
				req.IdentifiedSensors = append(req.IdentifiedSensors,
					&leaflabapipb.IdentifiedSensor{SensorId: s.SensorID, Config: cfg})
			}
			resp, err := client.PushDeviceConfig(ctx, req)
			return PushDeviceConfigOutput{Version: resp.GetVersion()}, err
		})

	addConfigTool(srv, "add_sensor_chip", "AddSensorChip",
		"Add a sensor chip to a board you own or a shared board you help run, naming each measurement to add."+retireHelp,
		func(ctx context.Context, in AddSensorChipInput) (SensorChangeSubmittedOutput, error) {
			chip, err := parseChipType(in.ChipType)
			if err != nil {
				return SensorChangeSubmittedOutput{}, err
			}
			req := &leaflabapipb.AddSensorChipRequest{
				BoardId: in.BoardID, ChipType: chip, I2CAddress: in.I2CAddress,
				Mux: muxHop(in.Mux), RetireSensorIds: in.RetireSensorIDs,
			}
			for _, s := range in.Sensors {
				sensorType, err := parseSensorType(s.SensorType)
				if err != nil {
					return SensorChangeSubmittedOutput{}, err
				}
				req.Sensors = append(req.Sensors, &leaflabapipb.ChipSensorName{SensorType: sensorType, Name: s.Name})
			}
			resp, err := client.AddSensorChip(ctx, req)
			return SensorChangeSubmittedOutput{ChangeID: resp.GetChangeId()}, err
		})

	addConfigTool(srv, "rewire_chip", "RewireChip",
		"Move every sensor on a chip to a new I2C address and/or mux position."+retireHelp,
		func(ctx context.Context, in RewireChipInput) (SensorChangeSubmittedOutput, error) {
			resp, err := client.RewireChip(ctx, &leaflabapipb.RewireChipRequest{
				SensorId: in.SensorID, I2CAddress: in.I2CAddress,
				Mux: muxHop(in.Mux), RetireSensorIds: in.RetireSensorIDs,
			})
			return SensorChangeSubmittedOutput{ChangeID: resp.GetChangeId()}, err
		})

	addConfigTool(srv, "rename_board", "RenameBoard", "Rename a board you own or a shared board you help run.",
		func(ctx context.Context, in RenameBoardInput) (DoneOutput, error) {
			_, err := client.RenameBoard(ctx, &leaflabapipb.RenameBoardRequest{BoardId: in.BoardID, Name: in.Name})
			return DoneOutput{OK: err == nil}, err
		})

	addConfigTool(srv, "rename_sensor", "RenameSensor", "Rename a sensor on a board you own or a shared board you help run."+retireHelp,
		func(ctx context.Context, in RenameSensorInput) (DoneOutput, error) {
			_, err := client.RenameSensor(ctx, &leaflabapipb.RenameSensorRequest{
				SensorId: in.SensorID, Name: in.Name, RetireSensorIds: in.RetireSensorIDs,
			})
			return DoneOutput{OK: err == nil}, err
		})

	addConfigTool(srv, "retire_sensor", "RetireSensor",
		"Retire a sensor on a board you own or a shared board you help run: the board stops reading it and past readings are kept. "+
			"Adding it again under its name continues its history.",
		func(ctx context.Context, in RetireSensorInput) (DoneOutput, error) {
			_, err := client.RetireSensor(ctx, &leaflabapipb.RetireSensorRequest{SensorId: in.SensorID})
			return DoneOutput{OK: err == nil}, err
		})

	addConfigTool(srv, "place_sensor", "PlaceSensor", "Set the location of a sensor on a board you own or a shared board you help run, in a location you own or one shared with the household.",
		func(ctx context.Context, in PlaceSensorInput) (DoneOutput, error) {
			_, err := client.PlaceSensor(ctx, &leaflabapipb.PlaceSensorRequest{SensorId: in.SensorID, RegionId: in.RegionID})
			return DoneOutput{OK: err == nil}, err
		})

	addConfigTool(srv, "set_board_region", "SetBoardRegion",
		"Set or clear the location of a board you own or a shared board you help run, in a location you own or one shared with the household. Sensors are not moved.",
		func(ctx context.Context, in SetBoardRegionInput) (SetBoardRegionOutput, error) {
			resp, err := client.SetBoardRegion(ctx, &leaflabapipb.SetBoardRegionRequest{BoardId: in.BoardID, RegionId: in.RegionID})
			if err != nil {
				return SetBoardRegionOutput{}, err
			}
			out := SetBoardRegionOutput{
				BoardID: resp.GetBoardId(), RegionID: resp.RegionId, RegionName: resp.GetRegionName(),
				Sensors: make([]BoardSensorPlacementItem, 0, len(resp.GetSensors())),
			}
			for _, s := range resp.GetSensors() {
				out.Sensors = append(out.Sensors, BoardSensorPlacementItem{
					SensorID: s.GetSensorId(), SensorName: s.GetSensorName(),
					RegionID: s.RegionId, RegionName: s.GetRegionName(),
				})
			}
			return out, nil
		})

	addConfigTool(srv, "create_location", "CreateRegion", "Create a location, optionally inside another.",
		func(ctx context.Context, in CreateLocationInput) (CreateLocationOutput, error) {
			resp, err := client.CreateRegion(ctx, &leaflabapipb.CreateRegionRequest{Name: in.Name, ParentRegionId: in.ParentRegionID})
			return CreateLocationOutput{RegionID: resp.GetRegionId()}, err
		})

	addConfigTool(srv, "rename_location", "RenameRegion", "Rename a location.",
		func(ctx context.Context, in RenameLocationInput) (DoneOutput, error) {
			_, err := client.RenameRegion(ctx, &leaflabapipb.RenameRegionRequest{RegionId: in.RegionID, Name: in.Name})
			return DoneOutput{OK: err == nil}, err
		})

	addConfigTool(srv, "move_location", "ReparentRegion", "Move a location, with everything inside it, under another.",
		func(ctx context.Context, in MoveLocationInput) (DoneOutput, error) {
			_, err := client.ReparentRegion(ctx, &leaflabapipb.ReparentRegionRequest{RegionId: in.RegionID, ParentRegionId: in.ParentRegionID})
			return DoneOutput{OK: err == nil}, err
		})

	addConfigTool(srv, "create_enrolment_code", "CreateEnrolmentCode",
		"Issue a one-time code to enrol a new board. The code is returned only here.",
		func(ctx context.Context, _ CreateEnrolmentCodeInput) (EnrolmentCodeOutput, error) {
			resp, err := client.CreateEnrolmentCode(ctx, &leaflabapipb.CreateEnrolmentCodeRequest{})
			if err != nil {
				return EnrolmentCodeOutput{}, err
			}
			return EnrolmentCodeOutput{Code: resp.GetCode(), CodeID: resp.GetCodeId(), ExpiresAt: formatPBTime(resp.GetExpiresAt())}, nil
		})

	addConfigTool(srv, "create_repair_code", "CreateRepairCode",
		"Issue a one-time code to re-pair a board you own. Re-pairing a shared board stays with its owner. The code is returned only here.",
		func(ctx context.Context, in CreateRepairCodeInput) (EnrolmentCodeOutput, error) {
			resp, err := client.CreateRepairCode(ctx, &leaflabapipb.CreateRepairCodeRequest{BoardId: in.BoardID})
			if err != nil {
				return EnrolmentCodeOutput{}, err
			}
			return EnrolmentCodeOutput{Code: resp.GetCode(), CodeID: resp.GetCodeId(), ExpiresAt: formatPBTime(resp.GetExpiresAt())}, nil
		})
}

func sensorConfig(in SensorConfigInput) (*configpb.SensorConfig, error) {
	sensorType, err := parseSensorType(in.SensorType)
	if err != nil {
		return nil, err
	}
	chip, err := parseChipType(in.ChipType)
	if err != nil {
		return nil, err
	}
	cfg := &configpb.SensorConfig{
		I2CAddress: in.I2CAddress, Name: in.Name, Enabled: in.Enabled, PollIntervalMs: in.PollIntervalMs,
		SensorType: sensorType, ChipType: chip, RegionId: in.RegionID,
	}
	for _, hop := range in.Mux {
		cfg.MuxPath = append(cfg.MuxPath, muxHop(&hop))
	}
	return cfg, nil
}
