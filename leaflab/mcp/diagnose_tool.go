package main

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DiagnoseBoardInput is the input schema for diagnose_board.
type DiagnoseBoardInput struct {
	BoardID int64 `json:"board_id"`
}

// DiagnoseSensorItem is one sensor's state and last reading time on a board.
type DiagnoseSensorItem struct {
	SensorID       int64  `json:"sensor_id"`
	Name           string `json:"name"`
	SensorType     string `json:"sensor_type"`
	ChipType       string `json:"chip_type"`
	State          string `json:"state" jsonschema:"active, inactive, retired, or unavailable when the board has not reported"`
	ReportingState string `json:"reporting_state"`
	LastReadingAt  string `json:"last_reading_at" jsonschema:"time of the sensor's last reading, or unavailable when it has never read"`
	Disabled       string `json:"disabled" jsonschema:"yes, no, or unavailable when the board's accepted config is unknown"`
}

// DiagnoseChangeItem is one pending or refused change and its reason.
type DiagnoseChangeItem struct {
	ChangeID    int64  `json:"change_id"`
	Kind        string `json:"kind"`
	ChipType    string `json:"chip_type"`
	Status      string `json:"status" jsonschema:"waiting, rejected, accepted_not_reported, configured_no_readings or live"`
	Reason      string `json:"reason" jsonschema:"why the change was refused, or unavailable when none was given"`
	SubmittedAt string `json:"submitted_at"`
}

// DiagnoseBoardOutput is the output schema for diagnose_board.
type DiagnoseBoardOutput struct {
	BoardID            int64                `json:"board_id"`
	DeviceID           string               `json:"device_id"`
	Name               string               `json:"name"`
	Online             string               `json:"online" jsonschema:"yes, no, or unavailable when the board has not reported"`
	LastHeardFrom      string               `json:"last_heard_from" jsonschema:"latest report time, or unavailable when the board has not reported"`
	RunningBuild       string               `json:"running_build" jsonschema:"build the board reports running, or unavailable when it has not reported"`
	LatestUpdateResult string               `json:"latest_update_result" jsonschema:"applied, rejected, download_failed, rolled_back, none, or unavailable when it has not reported"`
	LatestUpdateReason string               `json:"latest_update_reason" jsonschema:"reason for the latest update result, or unavailable when none was reported"`
	Sensors            []DiagnoseSensorItem `json:"sensors"`
	Changes            []DiagnoseChangeItem `json:"changes" jsonschema:"pending and refused changes with reasons"`
}

var errDiagnoseBoardNotImplemented = errors.New("diagnose_board: not implemented")

// registerDiagnoseTools registers the board diagnosis read tool.
func registerDiagnoseTools(srv *mcp.Server, client LeafLabMCPClient) {
	addOwnerReadTool(srv, "diagnose_board",
		"Gather what LeafLab knows about one of your boards: whether it is online, when it was last heard from, its running build and latest update result, each sensor's state and last reading time, and pending or refused changes with reasons. A fact LeafLab has not recorded is marked unavailable. LeafLab records no board type, so ask the user which board they have. "+ownershipScopeNote,
		func(ctx context.Context, in DiagnoseBoardInput) (DiagnoseBoardOutput, error) {
			return DiagnoseBoardOutput{}, errDiagnoseBoardNotImplemented
		})
}
