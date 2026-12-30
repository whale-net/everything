package main

import (
	"bytes"
	"context"
	"fmt"
	"time"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/rmq"
	"google.golang.org/protobuf/proto"
)

// FirmwareReportRow is one board_firmware_report row.
type FirmwareReportRow struct {
	RunningBuild      uint64
	HardwareTarget    string
	TrustAnchorMarker string
	AntiRollbackMark  uint64
	DevOTA            bool
	LastUpdateResult  string // "", applied, rejected, download_failed, rolled_back
	LastUpdateReason  string
	LoginKind         string // own | shared
	ConnectedAt       time.Time
}

func updateResultName(r firmwarepb.UpdateResult) string {
	switch r {
	case firmwarepb.UpdateResult_UPDATE_RESULT_APPLIED:
		return "applied"
	case firmwarepb.UpdateResult_UPDATE_RESULT_REJECTED:
		return "rejected"
	case firmwarepb.UpdateResult_UPDATE_RESULT_DOWNLOAD_FAILED:
		return "download_failed"
	case firmwarepb.UpdateResult_UPDATE_RESULT_ROLLED_BACK:
		return "rolled_back"
	}
	return ""
}

// loginKind classifies the reported broker username: empty or the shared
// user is "shared", anything else is the board's own login.
func (h *MessageHandler) loginKind(username string) string {
	if username == "" || username == h.sharedUsername {
		return "shared"
	}
	return "own"
}

// handleFirmwareReport records the board's connect-time report and re-sends
// the wanted config if the board does not hold it.
func (h *MessageHandler) handleFirmwareReport(ctx context.Context, deviceID string, body []byte) error {
	var rep firmwarepb.FirmwareReport
	if err := proto.Unmarshal(body, &rep); err != nil {
		return &rmq.PermanentError{Err: fmt.Errorf("unmarshal FirmwareReport: %w", err)}
	}

	boardID, err := h.repo.UpsertBoard(ctx, deviceID)
	if err != nil {
		return err
	}

	row := FirmwareReportRow{
		RunningBuild:      rep.RunningBuild,
		HardwareTarget:    rep.HardwareTarget,
		TrustAnchorMarker: rep.TrustAnchorMarker,
		AntiRollbackMark:  rep.AntiRollbackMark,
		DevOTA:            rep.DevOta,
		LastUpdateResult:  updateResultName(rep.LastUpdateResult),
		LastUpdateReason:  rep.UpdateReason,
		LoginKind:         h.loginKind(rep.MqttUsername),
		ConnectedAt:       time.Now(),
	}
	if err := h.repo.InsertFirmwareReport(ctx, boardID, row); err != nil {
		return err
	}
	h.logger.Info("firmware report recorded", "device_id", deviceID,
		"build", rep.RunningBuild, "login_kind", row.LoginKind)

	// The running build is the proof of installation: a board already on the
	// approved build ignores the offer and never reports it as applied.
	if rep.RunningBuild > 0 {
		if err := h.repo.MarkFirmwareApprovalInstalled(ctx, boardID, rep.RunningBuild); err != nil {
			return err
		}
	}

	return h.resendConfigIfDiverged(ctx, deviceID, boardID, rep.ConfigHash)
}

// resendConfigIfDiverged sends what LeafLab wants of the board when a change is
// still unsent or the board's applied config differs from the newest one. A new
// version is created only when the wanted sensors differ from that config's.
func (h *MessageHandler) resendConfigIfDiverged(ctx context.Context, deviceID string, boardID int64, reportedHash []byte) error {
	latest, err := h.repo.GetLatestSentConfig(ctx, boardID)
	if err != nil {
		return err
	}
	changes, err := h.repo.ListOpenChanges(ctx, boardID)
	if err != nil {
		return err
	}
	unsent := false
	for _, c := range changes {
		unsent = unsent || !c.Sent
	}
	held := latest != nil && bytes.Equal(configcompose.ConfigHash(latest.Config), reportedHash)
	if (latest == nil && len(changes) == 0) || (held && !unsent) {
		return nil
	}

	input, err := h.composeInput(ctx, deviceID, boardID)
	if err != nil {
		return err
	}
	sensors := configcompose.Compose(input)
	if latest == nil {
		if len(sensors) == 0 {
			return nil
		}
	} else if configcompose.SameSensors(sensors, latest.Config.Sensors) {
		if err := h.repo.MarkChangesReflected(ctx, boardID, int64(latest.Config.Version), latest.Accepted); err != nil {
			return err
		}
		if latest.Accepted && len(changes) > 0 {
			h.publishBoardEvent(ctx, boardID, sensorchange.EventChangeStatus)
		}
		if held {
			return nil
		}
		if err := h.publishConfig(ctx, deviceID, latest.Config); err != nil {
			return err
		}
		h.logger.Info("re-sent config",
			"device_id", deviceID, "version", latest.Config.Version, "board_had_config", len(reportedHash) > 0)
		return nil
	}
	// No sensor is being corrected, so no convergence counter applies.
	return h.publishCorrectiveConfig(ctx, deviceID, boardID, 0, &configpb.DeviceConfig{DeviceId: deviceID, Sensors: sensors})
}
