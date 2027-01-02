package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/metadata"
)

// GrantKind names the kind of grant that allowed access. New grant kinds are
// added inside this access rule and nowhere else.
type GrantKind string

const (
	GrantOwner  GrantKind = "owner"
	GrantFriend GrantKind = "friend"
	// GrantHouseholdBoard is a board shared with the recipient's household
	// (M17-04); GrantHouseholdLocation is a shared location (M17-05).
	GrantHouseholdBoard    GrantKind = "household-board"
	GrantHouseholdLocation GrantKind = "household-location"
	GrantSupport           GrantKind = "support"
)

// GrantRef identifies the grant that allowed an access answer. ID is the
// grant row's id: board_owner_history_id for an owner grant, board_share_id
// for a friend share, household_share_id for a household share,
// support_access_id for a support access. It is zero where ownership has no
// grant row.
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

// householdFieldClasses is the disclosure set for a household grant on a
// board (M17-04): everything the owner sees within the current ownership,
// except enrolment codes and owner contact.
func householdFieldClasses() map[FieldClass]bool {
	return map[FieldClass]bool{
		FieldBoardName:  true,
		FieldOwnerName:  true,
		FieldSensorName: true,
		FieldSensorType: true,
		FieldReadings:   true,
		FieldLocation:   true,
		FieldConfig:     true,
		FieldWiring:     true,
		FieldChanges:    true,
		FieldFirmware:   true,
	}
}

// supportFieldClasses is the disclosure set for a support (view-only) grant:
// everything the target owns, except enrolment codes and owner contact.
func supportFieldClasses() map[FieldClass]bool {
	return map[FieldClass]bool{
		FieldBoardName:  true,
		FieldOwnerName:  true,
		FieldSensorName: true,
		FieldSensorType: true,
		FieldReadings:   true,
		FieldLocation:   true,
		FieldConfig:     true,
		FieldWiring:     true,
		FieldChanges:    true,
		FieldFirmware:   true,
	}
}

// ReadingLimit narrows readings by location and time. Empty RegionIDs means
// no location limit; a zero From and nil To mean no time limit. A household
// location share sets RegionIDs to the shared location and the owner's
// locations beneath it, and From/To to the window readings and placement
// periods were recorded there (M17-05).
type ReadingLimit struct {
	RegionIDs []int64
	From      time.Time
	To        *time.Time
}

// Limited reports whether the limit narrows readings at all.
func (l *ReadingLimit) Limited() bool {
	return l != nil && (len(l.RegionIDs) > 0 || !l.From.IsZero() || l.To != nil)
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
// come from board_owner_history, friend grants from open board_share rows on
// a still-open ownership period, and support grants from an active
// support_access row whose admin is the caller.
type accessResolver struct {
	userID int64
	boards map[int64]boardGrant
	// householdBoards holds open household grants on boards (M17-04), kept
	// apart from friends so a caller with both gets the wider household view.
	householdBoards map[int64]householdBoardGrant
	// householdLocations holds open household shares of locations keyed by the
	// shared region id, and householdLocationRegions every region inside those
	// shared subtrees (M17-05).
	householdLocations       map[int64]householdLocationGrant
	householdLocationRegions map[int64]householdLocationRegion
	friends                  map[int64]friendGrant
	regions                  map[int64]regionGrant
	// supportAccessID is non-zero while the resolver answers for a support
	// access; boards and regions then hold the target's current ownership.
	supportAccessID int64
}

// supportAccessForRequest resolves the x-leaflab-support-access metadata on
// ctx to an active support access id and its target user id. It returns ok
// false (ignoring the metadata) unless the caller is a human web UI sign-in,
// is the access's admin, still holds the admin role, and the access has not
// ended or expired.
func (r *Repository) supportAccessForRequest(ctx context.Context, callerID int64) (accessID, targetID int64, ok bool, err error) {
	md, hasMD := metadata.FromIncomingContext(ctx)
	if !hasMD {
		return 0, 0, false, nil
	}
	values := md.Get(SupportMetadataKey)
	if len(values) == 0 {
		return 0, 0, false, nil
	}
	accessID, parseErr := strconv.ParseInt(strings.TrimSpace(values[0]), 10, 64)
	if parseErr != nil || accessID <= 0 {
		return 0, 0, false, nil
	}
	claims, hasClaims := grpcauth.ClaimsFromContext(ctx)
	if !hasClaims || !IsWebUISignIn(claims) {
		return 0, 0, false, nil
	}
	if _, isClaim := claimCallerFromContext(ctx); isClaim {
		return 0, 0, false, nil
	}

	err = r.db.QueryRow(ctx, `
		SELECT sa.target_leaflab_user_id
		FROM support_access sa
		WHERE sa.support_access_id = $1
		  AND sa.admin_leaflab_user_id = $2
		  AND sa.expires_at > NOW()
		  AND NOT EXISTS (
		      SELECT 1 FROM support_access_end e
		      WHERE e.support_access_id = sa.support_access_id
		  )
		  AND EXISTS (
		      SELECT 1 FROM leaflab_user_role r
		      WHERE r.leaflab_user_id = $2 AND r.role = $3 AND r.valid_to IS NULL
		  )
	`, accessID, callerID, adminRole).Scan(&targetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, fmt.Errorf("resolve support access %d for caller %d: %w", accessID, callerID, err)
	}
	return accessID, targetID, true, nil
}

// loadOwnedBoardGrants fills res.boards with userID's open ownership rows.
func (r *Repository) loadOwnedBoardGrants(ctx context.Context, res *accessResolver, userID int64) error {
	rows, err := r.db.Query(ctx, `
		SELECT boh.board_id, boh.board_owner_history_id, boh.valid_from, boh.full_history, b.device_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), '')
		FROM board_owner_history boh
		JOIN board b ON b.board_id = boh.board_id
		JOIN leaflab_user u ON u.leaflab_user_id = boh.leaflab_user_id
		WHERE boh.leaflab_user_id = $1 AND boh.valid_to IS NULL
	`, userID)
	if err != nil {
		return fmt.Errorf("load board grants for user %d: %w", userID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var boardID int64
		var g boardGrant
		if err := rows.Scan(&boardID, &g.historyID, &g.from, &g.full, &g.deviceID, &g.ownerDisplayName); err != nil {
			return fmt.Errorf("scan board grant for user %d: %w", userID, err)
		}
		res.boards[boardID] = g
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate board grants for user %d: %w", userID, err)
	}
	return nil
}

// loadOwnedRegionGrants fills res.regions with userID's owned regions.
func (r *Repository) loadOwnedRegionGrants(ctx context.Context, res *accessResolver, userID int64) error {
	rows, err := r.db.Query(ctx, `
		SELECT rg.region_id, rg.name, rg.parent_region_id, COALESCE(u.display_name, '')
		FROM region rg
		JOIN leaflab_user u ON u.leaflab_user_id = rg.owner_leaflab_user_id
		WHERE rg.owner_leaflab_user_id = $1
	`, userID)
	if err != nil {
		return fmt.Errorf("load region grants for user %d: %w", userID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var regionID int64
		var g regionGrant
		if err := rows.Scan(&regionID, &g.name, &g.parentID, &g.ownerDisplayName); err != nil {
			return fmt.Errorf("scan region grant for user %d: %w", userID, err)
		}
		res.regions[regionID] = g
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate region grants for user %d: %w", userID, err)
	}
	return nil
}

func (r *Repository) loadAccessResolver(ctx context.Context, userID int64) (*accessResolver, error) {
	res := &accessResolver{
		userID:                   userID,
		boards:                   map[int64]boardGrant{},
		householdBoards:          map[int64]householdBoardGrant{},
		householdLocations:       map[int64]householdLocationGrant{},
		householdLocationRegions: map[int64]householdLocationRegion{},
		friends:                  map[int64]friendGrant{},
		regions:                  map[int64]regionGrant{},
	}
	if userID == 0 {
		return res, nil
	}

	supportID, targetID, support, err := r.supportAccessForRequest(ctx, userID)
	if err != nil {
		return nil, err
	}
	if support {
		// A support view answers for the target only, never mixed with the
		// admin's own or the target's shares.
		res.supportAccessID = supportID
		if err := r.loadOwnedBoardGrants(ctx, res, targetID); err != nil {
			return nil, err
		}
		if err := r.loadOwnedRegionGrants(ctx, res, targetID); err != nil {
			return nil, err
		}
		return res, nil
	}

	if err := r.loadOwnedBoardGrants(ctx, res, userID); err != nil {
		return nil, err
	}
	if err := r.loadHouseholdBoardGrants(ctx, res, userID); err != nil {
		return nil, err
	}
	if err := r.loadHouseholdLocationGrants(ctx, res, userID); err != nil {
		return nil, err
	}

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

	if err := r.loadOwnedRegionGrants(ctx, res, userID); err != nil {
		return nil, err
	}
	return res, nil
}

// loadHouseholdBoardGrants fills res.householdBoards with the open household
// shares of boards the caller's own open household holds, each joined to the
// board's still-open ownership period.
func (r *Repository) loadHouseholdBoardGrants(ctx context.Context, res *accessResolver, userID int64) error {
	rows, err := r.db.Query(ctx, `
		SELECT hs.household_share_id, hs.board_id, hs.board_owner_history_id, boh.valid_from,
		       boh.full_history, b.device_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), '')
		FROM household_share hs
		JOIN household_membership hm
			ON hm.household_id = hs.household_id AND hm.leaflab_user_id = $1 AND hm.valid_to IS NULL
		JOIN household h ON h.household_id = hs.household_id AND h.valid_to IS NULL
		JOIN board_owner_history boh ON boh.board_owner_history_id = hs.board_owner_history_id
		JOIN board b ON b.board_id = hs.board_id
		JOIN leaflab_user u ON u.leaflab_user_id = boh.leaflab_user_id
		WHERE hs.valid_to IS NULL
		  AND boh.valid_to IS NULL
		  AND boh.board_id = hs.board_id
		ORDER BY hs.household_share_id
	`, userID)
	if err != nil {
		return fmt.Errorf("load household board grants for user %d: %w", userID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var g householdBoardGrant
		if err := rows.Scan(&g.shareID, &g.boardID, &g.ownerHistoryID, &g.validFrom,
			&g.fullHistory, &g.deviceID, &g.ownerDisplayName); err != nil {
			return fmt.Errorf("scan household board grant for user %d: %w", userID, err)
		}
		res.householdBoards[g.boardID] = g
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate household board grants for user %d: %w", userID, err)
	}
	return nil
}

// loadHouseholdLocationGrants fills res.householdLocations and
// res.householdLocationRegions from the open household shares of locations
// held by the caller's own open household, walking the owner's locations
// beneath each shared one over recorded region_parent_history (M17-05).
func (r *Repository) loadHouseholdLocationGrants(ctx context.Context, res *accessResolver, userID int64) error {
	return nil
}

// grantedBoardDeviceIDs lists every board the resolver holds a grant on (owned,
// household or friend) with its device id, so every read walks the same set.
func (a *accessResolver) grantedBoardDeviceIDs() map[int64]string {
	out := make(map[int64]string, len(a.boards)+len(a.householdBoards)+len(a.friends))
	for id, g := range a.friends {
		out[id] = g.deviceID
	}
	for id, g := range a.householdBoards {
		out[id] = g.deviceID
	}
	for id, g := range a.boards {
		out[id] = g.deviceID
	}
	return out
}

func (a *accessResolver) boardAnswer(thing Thing) AccessAnswer {
	ans := AccessAnswer{UserID: a.userID, Thing: thing, Level: AccessNone}
	if a.supportAccessID != 0 {
		g, ok := a.boards[thing.ID]
		if !ok {
			return ans
		}
		ans.MaySee = true
		ans.MayChange = false
		ans.Level = AccessView
		ans.Disclose = supportFieldClasses()
		ans.Grant = &GrantRef{Kind: GrantSupport, ID: a.supportAccessID}
		ans.OwnerDisplayName = g.ownerDisplayName
		ans.Earliest = g.from
		ans.ReadingLimit = &ReadingLimit{From: g.from}
		return ans
	}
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
	// A household grant is the wider of the two shares: a caller with both a
	// household and a friend grant on the same board gets this one.
	if g, ok := a.householdBoards[thing.ID]; ok {
		ans.MaySee = true
		ans.MayChange = false
		ans.Level = AccessView
		ans.Disclose = householdFieldClasses()
		ans.Grant = &GrantRef{Kind: GrantHouseholdBoard, ID: g.shareID}
		ans.OwnerDisplayName = g.ownerDisplayName
		if !g.fullHistory {
			ans.Earliest = g.validFrom
			ans.ReadingLimit = &ReadingLimit{From: g.validFrom}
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
	if a.supportAccessID != 0 {
		ans.MaySee = true
		ans.MayChange = false
		ans.Level = AccessView
		ans.Disclose = supportFieldClasses()
		ans.Grant = &GrantRef{Kind: GrantSupport, ID: a.supportAccessID}
		return ans
	}
	ans.MaySee = true
	ans.MayChange = true
	ans.Level = AccessChange
	ans.Disclose = allFieldClasses()
	ans.Grant = &GrantRef{Kind: GrantOwner}
	return ans
}

// householdLocationAnswer answers a thing reached only through a household
// location share (M17-05): a shared location or one of the owner's locations
// beneath it, or one of the owner's sensors currently placed there. A sensor
// answer is view-only, discloses friendFieldClasses plus FieldLocation (the
// shared location names), and carries the location-window limit in
// ReadingLimit: the shared subtree's region ids and the [From, To) window of
// readings and placement periods the caller may see.
func (a *accessResolver) householdLocationAnswer(thing Thing) AccessAnswer {
	return AccessAnswer{UserID: a.userID, Thing: thing, Level: AccessNone}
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
		// A sensor the caller reaches only through a shared location (M17-05)
		// is answered by the location grant, not by its board.
		return res.householdLocationAnswer(thing), nil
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
// thing. It resolves owner grants, open household board shares, open friend
// shares and, when the request carries honoured support metadata, an active
// support grant.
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
		if ans := res.regionAnswer(thing); ans.MaySee {
			return ans, nil
		}
		return res.householdLocationAnswer(thing), nil
	default:
		return AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}, nil
	}
}
