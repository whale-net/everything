package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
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

// handleFirmwareReport records the board's connect-time report and, when the
// board's applied config is missing or differs from the last accepted one,
// re-publishes the last accepted config (same version, no new DB row).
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

	return h.resendConfigIfDiverged(ctx, deviceID, rep.ConfigHash)
}

func (h *MessageHandler) resendConfigIfDiverged(ctx context.Context, deviceID string, reportedHash []byte) error {
	last, err := h.repo.GetLatestAcceptedConfig(ctx, deviceID)
	if err != nil {
		return fmt.Errorf("get latest accepted config for %s: %w", deviceID, err)
	}
	if last == nil || bytes.Equal(configcompose.ConfigHash(last), reportedHash) {
		return nil
	}
	wire, err := proto.Marshal(last)
	if err != nil {
		return fmt.Errorf("marshal last accepted config for %s: %w", deviceID, err)
	}
	routingKey := fmt.Sprintf("leaflab.%s.config", strings.ReplaceAll(deviceID, "/", "."))
	if err := h.publisher.Publish(ctx, correctiveConfigExchange, routingKey, wire); err != nil {
		return fmt.Errorf("re-send config for %s: %w", deviceID, err)
	}
	h.logger.Info("re-sent last accepted config on reconnect",
		"device_id", deviceID, "version", last.Version, "board_had_config", len(reportedHash) > 0)
	return nil
}
