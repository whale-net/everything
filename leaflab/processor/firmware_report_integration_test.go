//go:build integration

package main

import (
	"context"
	"testing"
	"time"
)

func TestInsertFirmwareReport_StoresFieldsAndNullsUnreported(t *testing.T) {
	repo, pool := newProcessorIntegrationTestDB(t)
	ctx := context.Background()
	boardID := seedProcessorBoard(t, pool, "fw-report-1")
	connected := time.Now().UTC().Truncate(time.Microsecond)

	full := FirmwareReportRow{
		RunningBuild: 42, HardwareTarget: "esp32c3", TrustAnchorMarker: "anchor-a",
		AntiRollbackMark: 7, DevOTA: true, LastUpdateResult: "rejected",
		LastUpdateReason: "bad signature", LoginKind: "own", ConnectedAt: connected,
	}
	if err := repo.InsertFirmwareReport(ctx, boardID, full); err != nil {
		t.Fatalf("insert full: %v", err)
	}
	if err := repo.InsertFirmwareReport(ctx, boardID, FirmwareReportRow{LoginKind: "shared", ConnectedAt: connected}); err != nil {
		t.Fatalf("insert sparse: %v", err)
	}

	type row struct {
		build, mark                 *int64
		target, anchor, result, rsn *string
		dev                         bool
		kind                        string
		conn                        *time.Time
	}
	rows, err := pool.Query(ctx, `
		SELECT running_build, anti_rollback_mark, hardware_target, trust_anchor_marker,
		       last_update_result, last_update_reason, dev_ota, login_kind, last_connect_at
		FROM board_firmware_report WHERE board_id = $1 ORDER BY board_firmware_report_id`, boardID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.build, &r.mark, &r.target, &r.anchor, &r.result, &r.rsn, &r.dev, &r.kind, &r.conn); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 rows, got %d", len(got))
	}
	f := got[0]
	if f.build == nil || *f.build != 42 || *f.mark != 7 || *f.target != "esp32c3" || *f.anchor != "anchor-a" ||
		*f.result != "rejected" || *f.rsn != "bad signature" || !f.dev || f.kind != "own" || f.conn == nil || !f.conn.Equal(connected) {
		t.Errorf("full row mismatch: %+v", f)
	}
	s := got[1]
	if s.build != nil || s.mark != nil || s.target != nil || s.anchor != nil || s.result != nil || s.rsn != nil || s.dev || s.kind != "shared" {
		t.Errorf("sparse row should store NULLs and shared login: %+v", s)
	}
}

func TestInsertFirmwareReport_RejectsInvalidValues(t *testing.T) {
	repo, pool := newProcessorIntegrationTestDB(t)
	boardID := seedProcessorBoard(t, pool, "fw-report-2")
	ctx := context.Background()
	if err := repo.InsertFirmwareReport(ctx, boardID, FirmwareReportRow{LoginKind: "bogus"}); err == nil {
		t.Error("expected login_kind check violation")
	}
	if err := repo.InsertFirmwareReport(ctx, boardID, FirmwareReportRow{LoginKind: "own", LastUpdateResult: "weird"}); err == nil {
		t.Error("expected last_update_result check violation")
	}
}
