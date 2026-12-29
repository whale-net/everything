//go:build integration

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	"github.com/whale-net/everything/libs/go/rmq"
	"google.golang.org/protobuf/proto"
)

// A firmware report showing the approved build running closes that board's
// pending approval (the processor's UPDATE), and nothing else.
func TestFirmwareApproval_MarkedInstalledByReport(t *testing.T) {
	repo, pool := newProcessorIntegrationTestDB(t)
	ctx := context.Background()
	h := NewMessageHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), repo, NewSensorCache(), nil)

	var userID, releaseID int64
	if err := pool.QueryRow(ctx, `INSERT INTO leaflab_user (oidc_sub) VALUES ('installed-owner')
		RETURNING leaflab_user_id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	sha := fmt.Sprintf("%064d", 0)
	if err := pool.QueryRow(ctx, `INSERT INTO firmware_release (build_number, hardware_target, trust_anchor_marker,
		signing_key_slot, image_sha256, payload_size_bytes, payload_sha256, git_commit, object_key, registry_artifact_id)
		VALUES (5, 'esp32', 'm', 0, $1, 1, $1, 'abc', 'fw/5', 'a5') RETURNING firmware_release_id`, sha).Scan(&releaseID); err != nil {
		t.Fatal(err)
	}
	approve := func(boardID int64, state string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO firmware_release_approval (board_id, firmware_release_id,
			approved_by_leaflab_user_id, state, state_changed_at) VALUES ($1, $2, $3, $4, NOW() - interval '1 hour')
			RETURNING firmware_release_approval_id`, boardID, releaseID, userID, state).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	report := func(build uint64) {
		t.Helper()
		body, err := proto.Marshal(&firmwarepb.FirmwareReport{RunningBuild: build})
		if err != nil {
			t.Fatal(err)
		}
		msg := rmq.Message{RoutingKey: "leaflab.installed-board.firmware.report", Body: body}
		if err := h.Handle(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id int64, want string, changed bool) {
		t.Helper()
		var state string
		var at time.Time
		if err := pool.QueryRow(ctx, `SELECT state, state_changed_at FROM firmware_release_approval
			WHERE firmware_release_approval_id = $1`, id).Scan(&state, &at); err != nil {
			t.Fatal(err)
		}
		if state != want || (time.Since(at) < time.Minute) != changed {
			t.Errorf("approval %d: state %q changed at %v, want %q changed=%v", id, state, at, want, changed)
		}
	}

	board := seedProcessorBoard(t, pool, "installed-board")
	otherBoard := seedProcessorBoard(t, pool, "installed-other")
	superseded := approve(board, "superseded")
	cancelled := approve(board, "cancelled")
	pending := approve(board, "pending")
	otherPending := approve(otherBoard, "pending")

	// Another build running, or none reported, leaves it pending.
	report(4)
	report(0)
	check(pending, "pending", false)

	// No "applied" result needed: the running build is enough.
	report(5)
	check(pending, "installed", true)
	check(superseded, "superseded", false)
	check(cancelled, "cancelled", false)
	check(otherPending, "pending", false)
}
