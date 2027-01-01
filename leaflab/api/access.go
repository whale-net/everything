package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// GrantKind names the kind of grant that allowed access. New grant kinds are
// added inside this access rule and nowhere else.
type GrantKind string

const (
	GrantOwner  GrantKind = "owner"
	GrantFriend GrantKind = "friend"
)

// GrantRef identifies the grant that allowed an access answer. ID is the
// grant row's id: board_owner_history_id for an owner grant, board_share_id
// for a share. It is zero where ownership has no grant row.
type GrantRef struct {
	Kind GrantKind
	ID   int64
}

// AccessLevel is how far a caller may go with a thing.
type AccessLevel string

const (
	AccessNone   AccessLevel = "none"
	AccessView   AccessLevel = "view"
	AccessChange AccessLevel = "change"
)

// FieldClass names a class of data an answer may disclose.
type FieldClass string

const (
	FieldBoardName    FieldClass = "board_name"
	FieldOwnerName    FieldClass = "owner_display_name"
	FieldSensorName   FieldClass = "sensor_name"
	FieldSensorType   FieldClass = "sensor_type"
	FieldReadings     FieldClass = "readings"
	FieldLocation     FieldClass = "location"
	FieldConfig       FieldClass = "config"
	FieldWiring       FieldClass = "wiring_history"
	FieldChanges      FieldClass = "sensor_changes"
	FieldFirmware     FieldClass = "firmware"
	FieldEnrolment    FieldClass = "enrolment"
	FieldOwnerContact FieldClass = "owner_email"
)

// allFieldClasses is the disclosure set for an owner.
func allFieldClasses() map[FieldClass]bool {
	return map[FieldClass]bool{
		FieldBoardName:    true,
		FieldOwnerName:    true,
		FieldSensorName:   true,
		FieldSensorType:   true,
		FieldReadings:     true,
		FieldLocation:     true,
		FieldConfig:       true,
		FieldWiring:       true,
		FieldChanges:      true,
		FieldFirmware:     true,
		FieldEnrolment:    true,
		FieldOwnerContact: true,
	}
}

// ReadingLimit narrows readings by location and time. Empty RegionIDs means
// no location limit; a zero From and nil To mean no time limit.
type ReadingLimit struct {
	RegionIDs []int64
	From      time.Time
	To        *time.Time
}

// ThingKind is the kind of thing an access answer is asked about.
type ThingKind string

const (
	ThingBoard  ThingKind = "board"
	ThingSensor ThingKind = "sensor"
	ThingRegion ThingKind = "region"
)

// Thing identifies the board, sensor or region a caller is asking about.
type Thing struct {
	Kind ThingKind
	ID   int64
}

// AccessAnswer is the single access rule's answer for one (user, thing).
// Callers use it to decide visibility, disclosure and the history window,
// and may only narrow results by the reported grant.
type AccessAnswer struct {
	UserID       int64
	Thing        Thing
	MaySee       bool
	MayChange    bool
	Level        AccessLevel
	Disclose     map[FieldClass]bool
	Earliest     time.Time
	ReadingLimit *ReadingLimit
	Grant        *GrantRef
}

// Discloses reports whether the answer allows disclosing class.
func (a AccessAnswer) Discloses(class FieldClass) bool {
	return a.MaySee && a.Disclose[class]
}

// Access is the one access rule deciding what userID may see and change on
// thing. Today it resolves owner access only; the friend grant kind is
// defined but not yet honoured.
func (r *Repository) Access(ctx context.Context, userID int64, thing Thing) (AccessAnswer, error) {
	ans := AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}
	if userID == 0 {
		return ans, nil
	}
	switch thing.Kind {
	case ThingBoard:
		return r.boardAccess(ctx, userID, thing)
	case ThingSensor:
		boardID, found, err := r.GetBoardIDForSensor(ctx, thing.ID)
		if err != nil {
			return ans, fmt.Errorf("access sensor %d: %w", thing.ID, err)
		}
		if !found {
			return ans, nil
		}
		return r.boardAccess(ctx, userID, Thing{Kind: ThingBoard, ID: boardID})
	case ThingRegion:
		return r.regionAccess(ctx, userID, thing)
	default:
		return ans, nil
	}
}

func (r *Repository) boardAccess(ctx context.Context, userID int64, thing Thing) (AccessAnswer, error) {
	ans := AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}
	var (
		historyID int64
		from      time.Time
		full      bool
	)
	err := r.db.QueryRow(ctx, `
		SELECT board_owner_history_id, valid_from, full_history
		FROM board_owner_history
		WHERE board_id = $1 AND leaflab_user_id = $2 AND valid_to IS NULL
	`, thing.ID, userID).Scan(&historyID, &from, &full)
	if errors.Is(err, pgx.ErrNoRows) {
		return ans, nil
	}
	if err != nil {
		return ans, fmt.Errorf("access board %d: %w", thing.ID, err)
	}
	ans.MaySee = true
	ans.MayChange = true
	ans.Level = AccessChange
	ans.Disclose = allFieldClasses()
	ans.Grant = &GrantRef{Kind: GrantOwner, ID: historyID}
	if !full {
		ans.Earliest = from
		ans.ReadingLimit = &ReadingLimit{From: from}
	}
	return ans, nil
}

func (r *Repository) regionAccess(ctx context.Context, userID int64, thing Thing) (AccessAnswer, error) {
	ans := AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}
	var owner *int64
	err := r.db.QueryRow(ctx, `
		SELECT owner_leaflab_user_id FROM region WHERE region_id = $1
	`, thing.ID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ans, nil
	}
	if err != nil {
		return ans, fmt.Errorf("access region %d: %w", thing.ID, err)
	}
	if owner == nil || *owner != userID {
		return ans, nil
	}
	ans.MaySee = true
	ans.MayChange = true
	ans.Level = AccessChange
	ans.Disclose = allFieldClasses()
	ans.Grant = &GrantRef{Kind: GrantOwner}
	return ans, nil
}
