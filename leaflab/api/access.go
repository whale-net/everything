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
	GrantOwner   GrantKind = "owner"
	GrantFriend  GrantKind = "friend"
	GrantSupport GrantKind = "support"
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

// friendFieldClasses is the disclosure set for a friend (view-only) grant.
// Location, configuration, wiring, sensor changes, firmware, enrolment and
// owner contact are never disclosed.
func friendFieldClasses() map[FieldClass]bool {
	return map[FieldClass]bool{
		FieldBoardName:  true,
		FieldOwnerName:  true,
		FieldSensorName: true,
		FieldSensorType: true,
		FieldReadings:   true,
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
	UserID           int64
	Thing            Thing
	MaySee           bool
	MayChange        bool
	Level            AccessLevel
	Disclose         map[FieldClass]bool
	Earliest         time.Time
	ReadingLimit     *ReadingLimit
	Grant            *GrantRef
	OwnerDisplayName string
}

// Discloses reports whether the answer allows disclosing class.
func (a AccessAnswer) Discloses(class FieldClass) bool {
	return a.MaySee && a.Disclose[class]
}

type boardGrant struct {
	historyID        int64
	from             time.Time
	full             bool
	deviceID         string
	ownerDisplayName string
}

type regionGrant struct {
	name             string
	parentID         *int64
	ownerDisplayName string
}

// accessResolver holds the grants for one user so every thing is decided by
// the same owner/field logic. Grant kinds are added here only: owner grants
// come from board_owner_history and friend grants from open board_share rows
// on a still-open ownership period.
type accessResolver struct {
	userID  int64
	boards  map[int64]boardGrant
	friends map[int64]friendGrant
	regions map[int64]regionGrant
}

func (r *Repository) loadAccessResolver(ctx context.Context, userID int64) (*accessResolver, error) {
	res := &accessResolver{
		userID:  userID,
		boards:  map[int64]boardGrant{},
		friends: map[int64]friendGrant{},
		regions: map[int64]regionGrant{},
	}
	if userID == 0 {
		return res, nil
	}

	rows, err := r.db.Query(ctx, `
		SELECT boh.board_id, boh.board_owner_history_id, boh.valid_from, boh.full_history, b.device_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), '')
		FROM board_owner_history boh
		JOIN board b ON b.board_id = boh.board_id
		JOIN leaflab_user u ON u.leaflab_user_id = boh.leaflab_user_id
		WHERE boh.leaflab_user_id = $1 AND boh.valid_to IS NULL
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("load board grants for user %d: %w", userID, err)
	}
	for rows.Next() {
		var boardID int64
		var g boardGrant
		if err := rows.Scan(&boardID, &g.historyID, &g.from, &g.full, &g.deviceID, &g.ownerDisplayName); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan board grant for user %d: %w", userID, err)
		}
		res.boards[boardID] = g
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate board grants for user %d: %w", userID, err)
	}
	rows.Close()

	frows, err := r.db.Query(ctx, `
		SELECT bs.board_share_id, bs.board_id, bs.board_owner_history_id, boh.valid_from,
		       boh.full_history, b.device_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), '')
		FROM board_share bs
		JOIN board_owner_history boh ON boh.board_owner_history_id = bs.board_owner_history_id
		JOIN board b ON b.board_id = bs.board_id
		JOIN leaflab_user u ON u.leaflab_user_id = boh.leaflab_user_id
		WHERE bs.recipient_leaflab_user_id = $1
		  AND bs.valid_to IS NULL
		  AND boh.valid_to IS NULL
		  AND boh.board_id = bs.board_id
		ORDER BY bs.board_share_id
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("load friend grants for user %d: %w", userID, err)
	}
	for frows.Next() {
		var g friendGrant
		if err := frows.Scan(&g.shareID, &g.boardID, &g.ownerHistoryID, &g.validFrom,
			&g.fullHistory, &g.deviceID, &g.ownerDisplayName); err != nil {
			frows.Close()
			return nil, fmt.Errorf("scan friend grant for user %d: %w", userID, err)
		}
		res.friends[g.boardID] = g
	}
	if err := frows.Err(); err != nil {
		frows.Close()
		return nil, fmt.Errorf("iterate friend grants for user %d: %w", userID, err)
	}
	frows.Close()

	rrows, err := r.db.Query(ctx, `
		SELECT rg.region_id, rg.name, rg.parent_region_id, COALESCE(u.display_name, '')
		FROM region rg
		JOIN leaflab_user u ON u.leaflab_user_id = rg.owner_leaflab_user_id
		WHERE rg.owner_leaflab_user_id = $1
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("load region grants for user %d: %w", userID, err)
	}
	for rrows.Next() {
		var regionID int64
		var g regionGrant
		if err := rrows.Scan(&regionID, &g.name, &g.parentID, &g.ownerDisplayName); err != nil {
			rrows.Close()
			return nil, fmt.Errorf("scan region grant for user %d: %w", userID, err)
		}
		res.regions[regionID] = g
	}
	if err := rrows.Err(); err != nil {
		rrows.Close()
		return nil, fmt.Errorf("iterate region grants for user %d: %w", userID, err)
	}
	rrows.Close()
	return res, nil
}

func (a *accessResolver) boardAnswer(thing Thing) AccessAnswer {
	ans := AccessAnswer{UserID: a.userID, Thing: thing, Level: AccessNone}
	if g, ok := a.boards[thing.ID]; ok {
		ans.MaySee = true
		ans.MayChange = true
		ans.Level = AccessChange
		ans.Disclose = allFieldClasses()
		ans.Grant = &GrantRef{Kind: GrantOwner, ID: g.historyID}
		ans.OwnerDisplayName = g.ownerDisplayName
		if !g.full {
			ans.Earliest = g.from
			ans.ReadingLimit = &ReadingLimit{From: g.from}
		}
		return ans
	}
	g, ok := a.friends[thing.ID]
	if !ok {
		return ans
	}
	ans.MaySee = true
	ans.MayChange = false
	ans.Level = AccessView
	ans.Disclose = friendFieldClasses()
	ans.Grant = &GrantRef{Kind: GrantFriend, ID: g.shareID}
	ans.OwnerDisplayName = g.ownerDisplayName
	if !g.fullHistory {
		ans.Earliest = g.validFrom
		ans.ReadingLimit = &ReadingLimit{From: g.validFrom}
	}
	return ans
}

func (a *accessResolver) regionAnswer(thing Thing) AccessAnswer {
	ans := AccessAnswer{UserID: a.userID, Thing: thing, Level: AccessNone}
	if _, ok := a.regions[thing.ID]; !ok {
		return ans
	}
	ans.MaySee = true
	ans.MayChange = true
	ans.Level = AccessChange
	ans.Disclose = allFieldClasses()
	ans.Grant = &GrantRef{Kind: GrantOwner}
	return ans
}

// sensorHiddenBy reports whether a sensor retired at retiredFrom is outside
// the history window the board answer allows.
func sensorHiddenBy(ans AccessAnswer, retiredFrom time.Time) bool {
	return !ans.Earliest.IsZero() && retiredFrom.Before(ans.Earliest)
}

func (r *Repository) sensorAccess(ctx context.Context, res *accessResolver, thing Thing) (AccessAnswer, error) {
	ans := AccessAnswer{UserID: res.userID, Thing: thing, Level: AccessNone}
	if res.userID == 0 {
		return ans, nil
	}
	boardID, found, err := r.GetBoardIDForSensor(ctx, thing.ID)
	if err != nil {
		return ans, fmt.Errorf("access sensor %d: %w", thing.ID, err)
	}
	if !found {
		return ans, nil
	}
	board := res.boardAnswer(Thing{Kind: ThingBoard, ID: boardID})
	if !board.MaySee {
		return ans, nil
	}
	var retiredFrom time.Time
	err = r.db.QueryRow(ctx, `
		SELECT valid_from FROM sensor_retirement_history
		WHERE sensor_id = $1 AND valid_to IS NULL
	`, thing.ID).Scan(&retiredFrom)
	switch {
	case err == nil:
		if sensorHiddenBy(board, retiredFrom) {
			return ans, nil
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return ans, fmt.Errorf("access sensor %d retirement: %w", thing.ID, err)
	}
	board.Thing = thing
	return board, nil
}

// Access is the one access rule deciding what userID may see and change on
// thing. It resolves owner grants and open friend shares.
func (r *Repository) Access(ctx context.Context, userID int64, thing Thing) (AccessAnswer, error) {
	res, err := r.loadAccessResolver(ctx, userID)
	if err != nil {
		return AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}, err
	}
	switch thing.Kind {
	case ThingBoard:
		return res.boardAnswer(thing), nil
	case ThingSensor:
		return r.sensorAccess(ctx, res, thing)
	case ThingRegion:
		return res.regionAnswer(thing), nil
	default:
		return AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}, nil
	}
}
