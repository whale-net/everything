package main

// Append-only record of who changed a board (M17-06). Every board write a
// handler performs records one row naming the actor, the credential behind an
// API token or agent change, when it happened, and the previous and new
// values, detailed enough to undo by hand. Reads show the last change and a
// recent change list to the owner and household members only (FieldChanges).

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// boardChangeKind names one kind of recorded board change.
const (
	boardChangeKindRename          = "board_rename"
	boardChangeKindSensorAdd       = "sensor_add"
	boardChangeKindSensorRewire    = "sensor_rewire"
	boardChangeKindSensorRename    = "sensor_rename"
	boardChangeKindSensorRetire    = "sensor_retire"
	boardChangeKindSensorUnretire  = "sensor_unretire"
	boardChangeKindSensorEnable    = "sensor_enable"
	boardChangeKindSensorPoll      = "sensor_poll_interval"
	boardChangeKindConfigPush      = "config_push"
	boardChangeKindBoardPlacement  = "board_placement"
	boardChangeKindSensorPlacement = "sensor_placement"
)

// boardChangeRecord is one row of board_change_log. SensorID is nil when the
// change is not about one sensor; CredentialID is nil when a signed-in web
// user made the change rather than a token or agent. PreviousValue and
// NewValue are JSON text, nil when the change has no value on that side.
type boardChangeRecord struct {
	BoardChangeLogID int64
	BoardID          int64
	ChangedAt        time.Time
	ActorUserID      int64
	// ActorDisplayName is filled on reads; display name only, never email.
	ActorDisplayName string
	CredentialID     *uuid.UUID
	ChangeKind       string
	SensorID         *int64
	SensorName       string
	Summary          string
	PreviousValue    json.RawMessage
	NewValue         json.RawMessage
}

// boardChangeStore backs board_change_log. It is a subset of *Repository.
type boardChangeStore interface {
	// InsertBoardChange appends one change and returns its id.
	InsertBoardChange(ctx context.Context, rec boardChangeRecord) (int64, error)
	// ListBoardChanges returns a board's changes newest first, at most limit
	// rows (limit <= 0 means the default).
	ListBoardChanges(ctx context.Context, boardID int64, limit int) ([]boardChangeRecord, error)
	// GetLatestBoardChange returns a board's newest change; found is false
	// when the board has none.
	GetLatestBoardChange(ctx context.Context, boardID int64) (boardChangeRecord, bool, error)
}

// boardChangeDefaultLimit bounds the recent change list returned with a board.
const boardChangeDefaultLimit = 20

// recordBoardChange appends one board change under the caller in ctx. The
// actor is the caller, and actor_credential_id is the token or agent
// credential in ctx when one authenticated the call.
// TODO(M17-06 implementation): resolve the actor from ctx, marshal values and
// insert the row; wire it into every board write handler.
func (s *LeafLabAPIServer) recordBoardChange(_ context.Context, _ boardChangeRecord) error {
	return errors.New("board change log: recordBoardChange not implemented")
}

// boardChangeProto converts one stored change to its wire shape.
// TODO(M17-06 implementation): fill every field once reads are wired.
func boardChangeProto(rec boardChangeRecord) *pb.BoardChange {
	out := &pb.BoardChange{
		BoardChangeLogId: rec.BoardChangeLogID,
		BoardId:          rec.BoardID,
		ActorDisplayName: rec.ActorDisplayName,
		ByCredential:     rec.CredentialID != nil,
		ChangeKind:       rec.ChangeKind,
		SensorId:         safeDeref(rec.SensorID),
		SensorName:       rec.SensorName,
		Summary:          rec.Summary,
		PreviousValue:    string(rec.PreviousValue),
		NewValue:         string(rec.NewValue),
	}
	if !rec.ChangedAt.IsZero() {
		out.ChangedAt = timestamppb.New(rec.ChangedAt)
	}
	return out
}

// InsertBoardChange appends one row to board_change_log.
// TODO(M17-06 implementation): insert the row.
func (r *Repository) InsertBoardChange(_ context.Context, _ boardChangeRecord) (int64, error) {
	return 0, errors.New("board change log: InsertBoardChange not implemented")
}

// ListBoardChanges returns a board's changes newest first.
// TODO(M17-06 implementation): query board_change_log joined to the actor's
// display name.
func (r *Repository) ListBoardChanges(_ context.Context, _ int64, _ int) ([]boardChangeRecord, error) {
	return nil, nil
}

// GetLatestBoardChange returns a board's newest change.
// TODO(M17-06 implementation): query the newest board_change_log row.
func (r *Repository) GetLatestBoardChange(_ context.Context, _ int64) (boardChangeRecord, bool, error) {
	return boardChangeRecord{}, false, nil
}
