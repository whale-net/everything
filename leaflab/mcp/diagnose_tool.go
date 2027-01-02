package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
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
	OwnerDisplayName   string               `json:"owner_display_name,omitempty"`
	AccessLevel        string               `json:"access_level,omitempty"`
}

// diagnoseUnavailable marks a fact LeafLab has not recorded or the caller
// cannot see, so it is never reported as zero or omitted.
const diagnoseUnavailable = "unavailable"

// registerDiagnoseTools registers the board diagnosis read tool.
func registerDiagnoseTools(srv *mcp.Server, client LeafLabMCPClient) {
	addOwnerReadTool(srv, "diagnose_board",
		"Gather what LeafLab knows about one of your boards or a board shared with your household (naming its owner and your access): whether it is online, when it was last heard from, its running build and latest update result, each sensor's state and last reading time, and pending or refused changes with reasons. A fact LeafLab has not recorded is marked unavailable. LeafLab records no board type, so ask the user which board they have. "+ownershipScopeNote,
		func(ctx context.Context, in DiagnoseBoardInput) (DiagnoseBoardOutput, error) {
			detail, err := client.GetBoardDetail(ctx, &leaflabapipb.GetBoardDetailRequest{BoardId: in.BoardID})
			if err != nil {
				return DiagnoseBoardOutput{}, err
			}
			firmware, err := client.GetBoardFirmwareStatus(ctx, &leaflabapipb.GetBoardFirmwareStatusRequest{BoardId: in.BoardID})
			if err != nil {
				return DiagnoseBoardOutput{}, err
			}
			boards, err := client.ListBoardsWithState(ctx, &leaflabapipb.ListBoardsWithStateRequest{})
			if err != nil {
				return DiagnoseBoardOutput{}, err
			}
			changes, err := client.ListSensorChanges(ctx, &leaflabapipb.ListSensorChangesRequest{BoardId: in.BoardID})
			if err != nil {
				return DiagnoseBoardOutput{}, err
			}

			out := DiagnoseBoardOutput{
				BoardID:            detail.GetBoardId(),
				DeviceID:           detail.GetDeviceId(),
				Name:               detail.GetBoardName(),
				Online:             diagnoseUnavailable,
				LastHeardFrom:      diagnoseUnavailable,
				RunningBuild:       diagnoseUnavailable,
				LatestUpdateResult: diagnoseUnavailable,
				LatestUpdateReason: diagnoseUnavailable,
				Sensors:            make([]DiagnoseSensorItem, 0, len(detail.GetSensors())),
				Changes:            make([]DiagnoseChangeItem, 0, len(changes.GetChanges())),
				OwnerDisplayName:   detail.GetOwnerDisplayName(),
				AccessLevel:        detail.GetAccessLevel(),
			}

			boardState := diagnoseBoardState(boards.GetBoards(), in.BoardID)
			var latestHeard time.Time
			reported := false
			if firmware.GetReported() {
				reported = true
				if ts := firmware.GetRunningBuild(); ts > 0 {
					out.RunningBuild = fmt.Sprintf("%d", ts)
				}
				if r := strings.TrimSpace(firmware.GetLastUpdateResult()); r != "" {
					out.LatestUpdateResult = r
				} else {
					out.LatestUpdateResult = "none"
				}
				if r := strings.TrimSpace(firmware.GetLastUpdateReason()); r != "" {
					out.LatestUpdateReason = r
				}
				latestHeard = latestDiagnoseTime(latestHeard, firmware.GetReportedAt())
				latestHeard = latestDiagnoseTime(latestHeard, firmware.GetLastConnectAt())
			}
			if boardState != nil && boardState.GetReportingState() != leaflabapipb.ReportingState_REPORTING_STATE_UNSPECIFIED &&
				boardState.GetReportingState() != leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED {
				reported = true
			}

			for _, s := range detail.GetSensors() {
				item := diagnoseSensorItem(s)
				if item.State != diagnoseUnavailable && s.GetReportingState() != leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED {
					reported = true
				}
				if s.GetLastHeard() != nil {
					reported = true
					latestHeard = latestDiagnoseTime(latestHeard, s.GetLastHeard())
				}
				out.Sensors = append(out.Sensors, item)
			}

			if reported {
				online := detail.GetOnline()
				if boardState != nil {
					online = boardState.GetOnline()
				}
				if online {
					out.Online = "yes"
				} else {
					out.Online = "no"
				}
			}
			if !latestHeard.IsZero() {
				out.LastHeardFrom = latestHeard.UTC().Format(time.RFC3339)
			}

			for _, c := range changes.GetChanges() {
				switch c.GetStatus() {
				case leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING,
					leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED:
					out.Changes = append(out.Changes, diagnoseChangeItem(c))
				}
			}
			return out, nil
		})
}

func diagnoseBoardState(boards []*leaflabapipb.BoardWithState, boardID int64) *leaflabapipb.BoardWithState {
	for _, b := range boards {
		if b.GetBoardId() == boardID {
			return b
		}
	}
	return nil
}

func latestDiagnoseTime(prev time.Time, ts *timestamppb.Timestamp) time.Time {
	if ts == nil || !ts.IsValid() {
		return prev
	}
	t := ts.AsTime()
	if prev.IsZero() || t.After(prev) {
		return t
	}
	return prev
}

func diagnoseSensorItem(s *leaflabapipb.SensorDetail) DiagnoseSensorItem {
	neverReported := s.GetReportingState() == leaflabapipb.ReportingState_REPORTING_STATE_UNSPECIFIED ||
		s.GetReportingState() == leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED
	state := diagnoseUnavailable
	if s.GetState() != leaflabapipb.SensorState_SENSOR_STATE_UNSPECIFIED &&
		!(neverReported && s.GetState() == leaflabapipb.SensorState_SENSOR_STATE_ACTIVE) {
		state = sensorStateName(s.GetState())
	}
	reporting := diagnoseUnavailable
	if s.GetReportingState() != leaflabapipb.ReportingState_REPORTING_STATE_UNSPECIFIED {
		reporting = reportingStateName(s.GetReportingState())
	}
	lastReading := formatPBTime(s.GetLastHeard())
	if lastReading == "" {
		lastReading = diagnoseUnavailable
	}
	disabled := diagnoseUnavailable
	if s.GetDisabled() {
		disabled = "yes"
	} else if !neverReported {
		disabled = "no"
	}
	return DiagnoseSensorItem{
		SensorID:       s.GetSensorId(),
		Name:           s.GetSensorName(),
		SensorType:     s.GetSensorTypeName(),
		ChipType:       chipTypeName(s.GetChipType()),
		State:          state,
		ReportingState: reporting,
		LastReadingAt:  lastReading,
		Disabled:       disabled,
	}
}

func diagnoseChangeItem(c *leaflabapipb.SensorChange) DiagnoseChangeItem {
	reason := strings.TrimSpace(c.GetRejectionReason())
	if reason == "" {
		reason = diagnoseUnavailable
	}
	return DiagnoseChangeItem{
		ChangeID:    c.GetChangeId(),
		Kind:        strings.ToLower(strings.TrimPrefix(c.GetKind().String(), "SENSOR_CHANGE_KIND_")),
		ChipType:    chipTypeName(c.GetChipType()),
		Status:      strings.ToLower(strings.TrimPrefix(c.GetStatus().String(), "SENSOR_CHANGE_STATUS_")),
		Reason:      reason,
		SubmittedAt: formatPBTime(c.GetSubmittedAt()),
	}
}
