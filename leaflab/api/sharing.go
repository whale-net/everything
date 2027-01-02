package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// shareRecipientRefusalMessage is the single refusal returned for every
// recipient email case: no account, several accounts or an unverified email.
const shareRecipientRefusalMessage = "that email did not match one verified LeafLab account; check the email and have that person sign in on the web once"

// sharingWebOnlyRefusalMessage refuses share changes from anything other than
// a person signed in to the LeafLab web UI.
const sharingWebOnlyRefusalMessage = "board shares can only be created or ended by a signed-in user in the LeafLab web UI"

// ErrBoardShareNotFound is returned when an open share id does not exist or
// the caller is neither its owner nor its recipient.
var ErrBoardShareNotFound = errors.New("board share not found")

// ErrBoardShareAlreadyOpen is returned when the board is already shared with
// the recipient; ending and re-sharing creates a new row instead.
var ErrBoardShareAlreadyOpen = errors.New("board is already shared with that account")

// ErrHouseholdShareNotFound is returned when an open household share id does
// not exist or is not on the caller's own item.
var ErrHouseholdShareNotFound = errors.New("household share not found")

// ErrHouseholdShareAlreadyOpen is returned when the item is already shared
// with the household; withdrawal and re-sharing creates a new row instead.
var ErrHouseholdShareAlreadyOpen = errors.New("item is already shared with that household")

// ErrNotRegionOwner means the caller does not currently own the region they
// named to share with their household.
var ErrNotRegionOwner = errors.New("user does not own the region")

// ErrHouseholdShareTargetInvalid means a household share named no single item
// or named one that is not a positive id.
var ErrHouseholdShareTargetInvalid = errors.New("household share needs exactly one board or one location")

// householdShareWebOnlyRefusalMessage refuses household share changes from
// anything other than a person signed in to the LeafLab web UI.
const householdShareWebOnlyRefusalMessage = "household shares can only be created or ended by a signed-in user in the LeafLab web UI"

// Share kinds, target kinds and access levels as the share rows carry them
// before they are rendered to the wire enums.
const (
	shareKindFriend    = "friend"
	shareKindHousehold = "household"

	shareTargetBoard    = "board"
	shareTargetLocation = "location"

	sharedAccessView    = "view"
	sharedAccessHelpRun = "help-run"
)

// shareRecipient is the account a share email resolves to.
type shareRecipient struct {
	UserID      int64
	DisplayName string
	Verified    bool
	Matches     int
}

// SharedWithMeRow is one open board or location share granted to a user,
// either by one friend or by the owner's household.
type SharedWithMeRow struct {
	BoardShareID     int64
	HouseholdShareID int64
	ShareKind        string // "friend" or "household"
	TargetKind       string // "board" or "location"
	TargetID         int64
	TargetName       string
	BoardID          int64
	BoardName        string
	OwnerDisplayName string
	ViewOnly         bool
	Access           string // "view" or "help-run"
	Since            time.Time
}

// SharedByMeRow is one open board or location share a user granted, either to
// one friend or to the caller's household.
type SharedByMeRow struct {
	BoardShareID          int64
	HouseholdShareID      int64
	ShareKind             string // "friend" or "household"
	TargetKind            string // "board" or "location"
	TargetID              int64
	TargetName            string
	BoardID               int64
	BoardName             string
	RecipientDisplayName  string
	SharedWithDisplayName string
	ViewOnly              bool
	Access                string // "view" or "help-run"
	Since                 time.Time
}

// sharingStore backs the share management RPCs (M15-04).
type sharingStore interface {
	FindShareRecipientByEmail(ctx context.Context, email string) (shareRecipient, error)
	CreateBoardShare(ctx context.Context, boardID, recipientUserID, ownerUserID int64) (BoardShare, error)
	EndBoardShare(ctx context.Context, shareID, enderUserID int64) error
	BoardShareBoardID(ctx context.Context, shareID int64) (int64, error)
	ListSharesWithRecipient(ctx context.Context, recipientUserID int64) ([]SharedWithMeRow, error)
	ListSharesByOwner(ctx context.Context, ownerUserID int64) ([]SharedByMeRow, error)
}

// HouseholdShareTarget names the one item a household share grants: a board
// (BoardID) or a location (RegionID, a region the sharer owns). Exactly one is
// non-zero.
type HouseholdShareTarget struct {
	BoardID  int64
	RegionID int64
}

// householdShareStore backs the household share RPCs (M17-04). Removing or
// leaving a household member closes that member's household shares through
// household.go's endHouseholdMembership path.
type householdShareStore interface {
	CreateHouseholdShare(ctx context.Context, target HouseholdShareTarget, ownerUserID int64) (HouseholdShare, error)
	EndHouseholdShare(ctx context.Context, shareID, enderUserID int64) error
	HouseholdShareTargetOf(ctx context.Context, shareID int64) (HouseholdShareTarget, error)
}

func (s *LeafLabAPIServer) householdShareStore() (householdShareStore, error) {
	store, ok := s.repo.(householdShareStore)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "household sharing is not available")
	}
	return store, nil
}

// WithGrantClientID records the agent/export login client so share writes
// refuse sign-ins obtained through it even when a handler is called directly.
func (s *LeafLabAPIServer) WithGrantClientID(id string) *LeafLabAPIServer {
	s.grantClientID = id
	return s
}

func (s *LeafLabAPIServer) sharingStore() (sharingStore, error) {
	store, ok := s.repo.(sharingStore)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "board sharing is not available")
	}
	return store, nil
}

// refuseSharingWrite keeps share creation and withdrawal exclusive to a web
// sign-in: API tokens, agent and notebook credentials, setup-agent claims and
// agent/export grant sign-ins are refused regardless of change access.
func (s *LeafLabAPIServer) refuseSharingWrite(ctx context.Context) error {
	return s.refuseWebOnlyCall(ctx, sharingWebOnlyRefusalMessage)
}

// refuseWebOnlyCall refuses anything but a person signed in to the LeafLab web
// UI: setup-agent claims, API tokens, agent and notebook credentials, and
// agent/export grant sign-ins, whatever their owner's roles or change access.
func (s *LeafLabAPIServer) refuseWebOnlyCall(ctx context.Context, message string) error {
	if _, isClaim := claimCallerFromContext(ctx); isClaim {
		return status.Error(codes.PermissionDenied, message)
	}
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "authentication required")
	}
	if claims.Issuer == apitoken.Issuer {
		return status.Error(codes.PermissionDenied, message)
	}
	if s.grantClientID != "" && claims.ClientID == s.grantClientID {
		return status.Error(codes.PermissionDenied, message)
	}
	return nil
}

// FindShareRecipientByEmail resolves an exact sign-in email to one account.
// Matches counts every account with that email so the caller can return one
// refusal for no account, several accounts and an unverified email alike.
func (r *Repository) FindShareRecipientByEmail(ctx context.Context, email string) (shareRecipient, error) {
	if email == "" {
		return shareRecipient{}, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT leaflab_user_id,
		       COALESCE(NULLIF(display_name, ''), NULLIF(preferred_username, ''), ''),
		       email_verified
		FROM leaflab_user
		WHERE email IS NOT NULL AND email = $1
		ORDER BY leaflab_user_id
	`, email)
	if err != nil {
		return shareRecipient{}, fmt.Errorf("find share recipient by email: %w", err)
	}
	defer rows.Close()

	var matches []shareRecipient
	for rows.Next() {
		var (
			id         int64
			name       string
			isVerified bool
		)
		if err := rows.Scan(&id, &name, &isVerified); err != nil {
			return shareRecipient{}, fmt.Errorf("scan share recipient: %w", err)
		}
		matches = append(matches, shareRecipient{UserID: id, DisplayName: name, Verified: isVerified, Matches: 1})
	}
	if err := rows.Err(); err != nil {
		return shareRecipient{}, fmt.Errorf("find share recipient by email: %w", err)
	}
	if len(matches) != 1 {
		return shareRecipient{Matches: len(matches)}, nil
	}
	return matches[0], nil
}

// CreateBoardShare records an open share under the board's current ownership
// period. The row binds the recipient account, never the email text.
func (r *Repository) CreateBoardShare(ctx context.Context, boardID, recipientUserID, ownerUserID int64) (BoardShare, error) {
	var share BoardShare
	err := r.db.QueryRow(ctx, `
		INSERT INTO board_share
			(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
		SELECT $1, $2, boh.board_owner_history_id, $3
		FROM board_owner_history boh
		WHERE boh.board_id = $1 AND boh.valid_to IS NULL AND boh.leaflab_user_id = $3
		RETURNING board_share_id, board_id, recipient_leaflab_user_id, board_owner_history_id,
		          valid_from, valid_to, created_by_leaflab_user_id, ended_by_leaflab_user_id
	`, boardID, recipientUserID, ownerUserID).Scan(
		&share.BoardShareID, &share.BoardID, &share.RecipientUserID, &share.BoardOwnerHistoryID,
		&share.ValidFrom, &share.ValidTo, &share.CreatedByUserID, &share.EndedByUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return BoardShare{}, ErrNotBoardOwner
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return BoardShare{}, ErrBoardShareAlreadyOpen
		}
		return BoardShare{}, fmt.Errorf("create board share for board %d: %w", boardID, err)
	}
	return share, nil
}

// EndBoardShare closes one open share, recording its end time and the user
// who ended it. Only the board's current owner (for the share's ownership
// period) or the recipient may end it; ended rows are kept and never reopen.
func (r *Repository) EndBoardShare(ctx context.Context, shareID, enderUserID int64) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE board_share bs
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2
		WHERE bs.board_share_id = $1
		  AND bs.valid_to IS NULL
		  AND (
		      bs.recipient_leaflab_user_id = $2
		      OR EXISTS (
		          SELECT 1 FROM board_owner_history boh
		          WHERE boh.board_owner_history_id = bs.board_owner_history_id
		            AND boh.valid_to IS NULL
		            AND boh.leaflab_user_id = $2
		      )
		  )
	`, shareID, enderUserID)
	if err != nil {
		return fmt.Errorf("end board share %d: %w", shareID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrBoardShareNotFound
	}
	return nil
}

// BoardShareBoardID resolves an open board share to its board, so a household
// member ending another user's share gets the owner-only refusal (M17-07).
// pgx.ErrNoRows when the share is unknown or already ended.
func (r *Repository) BoardShareBoardID(ctx context.Context, shareID int64) (int64, error) {
	var boardID int64
	err := r.db.QueryRow(ctx, `
		SELECT board_id FROM board_share
		WHERE board_share_id = $1 AND valid_to IS NULL
	`, shareID).Scan(&boardID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, pgx.ErrNoRows
		}
		return 0, fmt.Errorf("look up board share %d: %w", shareID, err)
	}
	return boardID, nil
}

// CreateHouseholdShare records an open household share of one board or one
// location the caller owns, granted to the caller's own household. A board
// share binds the board's current ownership period, so an ownership change
// ends it; a location share names the region the caller owns.
func (r *Repository) CreateHouseholdShare(ctx context.Context, target HouseholdShareTarget, ownerUserID int64) (HouseholdShare, error) {
	switch {
	case target.BoardID > 0 && target.RegionID == 0:
	case target.RegionID > 0 && target.BoardID == 0:
	default:
		return HouseholdShare{}, ErrHouseholdShareTargetInvalid
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return HouseholdShare{}, fmt.Errorf("begin create household share: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Only the item's owner may share it: check that before the caller's own
	// membership so a non-owner is refused as a non-owner.
	var owns bool
	if target.BoardID > 0 {
		err = tx.QueryRow(ctx, `
			SELECT EXISTS (
			    SELECT 1 FROM board_owner_history boh
			    WHERE boh.board_id = $1 AND boh.valid_to IS NULL AND boh.leaflab_user_id = $2
			)
		`, target.BoardID, ownerUserID).Scan(&owns)
		if err != nil {
			return HouseholdShare{}, fmt.Errorf("check ownership of board %d: %w", target.BoardID, err)
		}
		if !owns {
			return HouseholdShare{}, ErrNotBoardOwner
		}
	} else {
		err = tx.QueryRow(ctx, `
			SELECT EXISTS (
			    SELECT 1 FROM region rg
			    WHERE rg.region_id = $1 AND rg.owner_leaflab_user_id = $2
			)
		`, target.RegionID, ownerUserID).Scan(&owns)
		if err != nil {
			return HouseholdShare{}, fmt.Errorf("check ownership of region %d: %w", target.RegionID, err)
		}
		if !owns {
			return HouseholdShare{}, ErrNotRegionOwner
		}
	}

	// Share the caller's open membership so a membership ended concurrently
	// either closes the share this makes or is already closed when read.
	var householdID int64
	err = tx.QueryRow(ctx, `
		SELECT household_id FROM household_membership
		WHERE leaflab_user_id = $1 AND valid_to IS NULL
		FOR SHARE
	`, ownerUserID).Scan(&householdID)
	if errors.Is(err, pgx.ErrNoRows) {
		return HouseholdShare{}, ErrNotInHousehold
	}
	if err != nil {
		return HouseholdShare{}, fmt.Errorf("find household of user %d: %w", ownerUserID, err)
	}

	share := HouseholdShare{HouseholdID: householdID, CreatedByUserID: ownerUserID}
	if target.BoardID > 0 {
		err = tx.QueryRow(ctx, `
			INSERT INTO household_share
				(household_id, board_id, board_owner_history_id, created_by_leaflab_user_id)
			SELECT $1, boh.board_id, boh.board_owner_history_id, $3
			FROM board_owner_history boh
			WHERE boh.board_id = $2 AND boh.valid_to IS NULL AND boh.leaflab_user_id = $3
			RETURNING household_share_id, board_id, board_owner_history_id, valid_from
		`, householdID, target.BoardID, ownerUserID).Scan(
			&share.HouseholdShareID, &share.BoardID, &share.BoardOwnerHistoryID, &share.ValidFrom)
		if errors.Is(err, pgx.ErrNoRows) {
			return HouseholdShare{}, ErrNotBoardOwner
		}
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO household_share
				(household_id, region_id, created_by_leaflab_user_id)
			SELECT $1, rg.region_id, $3
			FROM region rg
			WHERE rg.region_id = $2 AND rg.owner_leaflab_user_id = $3
			RETURNING household_share_id, region_id, valid_from
		`, householdID, target.RegionID, ownerUserID).Scan(
			&share.HouseholdShareID, &share.RegionID, &share.ValidFrom)
		if errors.Is(err, pgx.ErrNoRows) {
			return HouseholdShare{}, ErrNotRegionOwner
		}
	}
	if err != nil {
		if isHouseholdUniqueViolation(err) {
			return HouseholdShare{}, ErrHouseholdShareAlreadyOpen
		}
		op := "board"
		if target.RegionID > 0 {
			op = "location"
		}
		return HouseholdShare{}, fmt.Errorf("create household share of %s: %w", op, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return HouseholdShare{}, fmt.Errorf("commit create household share: %w", err)
	}
	return share, nil
}

// EndHouseholdShare closes one open household share of the caller's own item,
// recording its end time and the user who ended it. Only the item's current
// owner may end it; ended rows are kept and never reopen.
func (r *Repository) EndHouseholdShare(ctx context.Context, shareID, enderUserID int64) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE household_share hs
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2
		WHERE hs.household_share_id = $1
		  AND hs.valid_to IS NULL
		  AND (
		      EXISTS (
		          SELECT 1 FROM board_owner_history boh
		          WHERE boh.board_owner_history_id = hs.board_owner_history_id
		            AND boh.valid_to IS NULL
		            AND boh.leaflab_user_id = $2
		      )
		      OR EXISTS (
		          SELECT 1 FROM region rg
		          WHERE rg.region_id = hs.region_id
		            AND rg.owner_leaflab_user_id = $2
		      )
		  )
	`, shareID, enderUserID)
	if err != nil {
		return fmt.Errorf("end household share %d: %w", shareID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrHouseholdShareNotFound
	}
	return nil
}

// HouseholdShareTargetOf resolves an open household share to the board or
// region it grants, so a household member ending another user's share gets
// the owner-only refusal (M17-07). pgx.ErrNoRows when the share is unknown or
// already ended.
func (r *Repository) HouseholdShareTargetOf(ctx context.Context, shareID int64) (HouseholdShareTarget, error) {
	var boardID, regionID *int64
	err := r.db.QueryRow(ctx, `
		SELECT board_id, region_id FROM household_share
		WHERE household_share_id = $1 AND valid_to IS NULL
	`, shareID).Scan(&boardID, &regionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return HouseholdShareTarget{}, pgx.ErrNoRows
		}
		return HouseholdShareTarget{}, fmt.Errorf("look up household share %d: %w", shareID, err)
	}
	target := HouseholdShareTarget{}
	if boardID != nil {
		target.BoardID = *boardID
	}
	if regionID != nil {
		target.RegionID = *regionID
	}
	return target, nil
}

// ListSharesWithRecipient returns the open shares granted to recipientUserID:
// friend board shares and the board and location shares held by the caller's
// own household.
func (r *Repository) ListSharesWithRecipient(ctx context.Context, recipientUserID int64) ([]SharedWithMeRow, error) {
	out, err := r.listFriendSharesWithRecipient(ctx, recipientUserID)
	if err != nil {
		return nil, err
	}
	household, err := r.listHouseholdSharesWithRecipient(ctx, recipientUserID)
	if err != nil {
		return nil, err
	}
	return append(out, household...), nil
}

// listFriendSharesWithRecipient returns recipientUserID's open friend shares.
func (r *Repository) listFriendSharesWithRecipient(ctx context.Context, recipientUserID int64) ([]SharedWithMeRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT bs.board_share_id, bs.board_id, COALESCE(b.name, ''),
		       COALESCE(NULLIF(o.display_name, ''), NULLIF(o.preferred_username, ''), ''),
		       TRUE, bs.valid_from
		FROM board_share bs
		JOIN board b ON b.board_id = bs.board_id
		JOIN board_owner_history boh
			ON boh.board_owner_history_id = bs.board_owner_history_id AND boh.valid_to IS NULL
		JOIN leaflab_user o ON o.leaflab_user_id = boh.leaflab_user_id
		WHERE bs.recipient_leaflab_user_id = $1 AND bs.valid_to IS NULL
		ORDER BY bs.board_share_id
	`, recipientUserID)
	if err != nil {
		return nil, fmt.Errorf("list shares with recipient %d: %w", recipientUserID, err)
	}
	defer rows.Close()

	out := make([]SharedWithMeRow, 0)
	for rows.Next() {
		var row SharedWithMeRow
		if err := rows.Scan(&row.BoardShareID, &row.BoardID, &row.BoardName,
			&row.OwnerDisplayName, &row.ViewOnly, &row.Since); err != nil {
			return nil, fmt.Errorf("scan share with recipient: %w", err)
		}
		row.ShareKind = shareKindFriend
		row.TargetKind = shareTargetBoard
		row.TargetID = row.BoardID
		row.TargetName = row.BoardName
		row.Access = sharedAccessView
		out = append(out, row)
	}
	return out, rows.Err()
}

// listHouseholdSharesWithRecipient returns the open household shares of the
// caller's own household: a board whose ownership period is still open, or a
// location the sharer still owns.
func (r *Repository) listHouseholdSharesWithRecipient(ctx context.Context, recipientUserID int64) ([]SharedWithMeRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT hs.household_share_id,
		       CASE WHEN hs.board_id IS NULL THEN 'location' ELSE 'board' END,
		       COALESCE(hs.board_id, hs.region_id),
		       COALESCE(b.name, rg.name, ''),
		       COALESCE(hs.board_id, 0),
		       COALESCE(b.name, ''),
		       COALESCE(NULLIF(o.display_name, ''), NULLIF(o.preferred_username, ''), ''),
		       hs.valid_from
		FROM household_share hs
		JOIN household_membership hm
			ON hm.household_id = hs.household_id AND hm.leaflab_user_id = $1 AND hm.valid_to IS NULL
		JOIN household h ON h.household_id = hs.household_id AND h.valid_to IS NULL
		JOIN leaflab_user o ON o.leaflab_user_id = hs.created_by_leaflab_user_id
		LEFT JOIN board b ON b.board_id = hs.board_id
		LEFT JOIN region rg ON rg.region_id = hs.region_id
		LEFT JOIN board_owner_history boh
			ON boh.board_owner_history_id = hs.board_owner_history_id AND boh.valid_to IS NULL
		WHERE hs.valid_to IS NULL
		  AND (hs.board_id IS NULL OR boh.board_owner_history_id IS NOT NULL)
		  AND (hs.region_id IS NULL OR rg.owner_leaflab_user_id = hs.created_by_leaflab_user_id)
		ORDER BY hs.household_share_id
	`, recipientUserID)
	if err != nil {
		return nil, fmt.Errorf("list household shares with recipient %d: %w", recipientUserID, err)
	}
	defer rows.Close()

	out := make([]SharedWithMeRow, 0)
	for rows.Next() {
		var (
			row        SharedWithMeRow
			targetKind string
		)
		if err := rows.Scan(&row.HouseholdShareID, &targetKind, &row.TargetID, &row.TargetName,
			&row.BoardID, &row.BoardName, &row.OwnerDisplayName, &row.Since); err != nil {
			return nil, fmt.Errorf("scan household share with recipient: %w", err)
		}
		row.ShareKind = shareKindHousehold
		row.TargetKind = targetKind
		row.Access = householdShareAccess(targetKind)
		row.ViewOnly = row.Access == sharedAccessView
		out = append(out, row)
	}
	return out, rows.Err()
}

// ListSharesByOwner returns the open shares the owner granted: friend board
// shares and the caller's own household shares of their boards and locations.
func (r *Repository) ListSharesByOwner(ctx context.Context, ownerUserID int64) ([]SharedByMeRow, error) {
	out, err := r.listFriendSharesByOwner(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	household, err := r.listHouseholdSharesByOwner(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	return append(out, household...), nil
}

// listFriendSharesByOwner returns the open friend shares ownerUserID granted.
func (r *Repository) listFriendSharesByOwner(ctx context.Context, ownerUserID int64) ([]SharedByMeRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT bs.board_share_id, bs.board_id, COALESCE(b.name, ''),
		       COALESCE(NULLIF(r.display_name, ''), NULLIF(r.preferred_username, ''), ''),
		       TRUE, bs.valid_from
		FROM board_share bs
		JOIN board b ON b.board_id = bs.board_id
		JOIN board_owner_history boh
			ON boh.board_owner_history_id = bs.board_owner_history_id AND boh.valid_to IS NULL
		JOIN leaflab_user r ON r.leaflab_user_id = bs.recipient_leaflab_user_id
		WHERE bs.created_by_leaflab_user_id = $1 AND bs.valid_to IS NULL
		ORDER BY bs.board_share_id
	`, ownerUserID)
	if err != nil {
		return nil, fmt.Errorf("list shares by owner %d: %w", ownerUserID, err)
	}
	defer rows.Close()

	out := make([]SharedByMeRow, 0)
	for rows.Next() {
		var row SharedByMeRow
		if err := rows.Scan(&row.BoardShareID, &row.BoardID, &row.BoardName,
			&row.RecipientDisplayName, &row.ViewOnly, &row.Since); err != nil {
			return nil, fmt.Errorf("scan share by owner: %w", err)
		}
		row.ShareKind = shareKindFriend
		row.TargetKind = shareTargetBoard
		row.TargetID = row.BoardID
		row.TargetName = row.BoardName
		row.SharedWithDisplayName = row.RecipientDisplayName
		row.Access = sharedAccessView
		out = append(out, row)
	}
	return out, rows.Err()
}

// listHouseholdSharesByOwner returns the open household shares ownerUserID
// granted, each naming the household's manager as who it is shared with.
func (r *Repository) listHouseholdSharesByOwner(ctx context.Context, ownerUserID int64) ([]SharedByMeRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT hs.household_share_id,
		       CASE WHEN hs.board_id IS NULL THEN 'location' ELSE 'board' END,
		       COALESCE(hs.board_id, hs.region_id),
		       COALESCE(b.name, rg.name, ''),
		       COALESCE(hs.board_id, 0),
		       COALESCE(b.name, ''),
		       COALESCE(NULLIF(m.display_name, ''), NULLIF(m.preferred_username, ''), ''),
		       hs.valid_from
		FROM household_share hs
		JOIN household h ON h.household_id = hs.household_id AND h.valid_to IS NULL
		JOIN leaflab_user m ON m.leaflab_user_id = h.created_by_leaflab_user_id
		LEFT JOIN board b ON b.board_id = hs.board_id
		LEFT JOIN region rg ON rg.region_id = hs.region_id
		LEFT JOIN board_owner_history boh
			ON boh.board_owner_history_id = hs.board_owner_history_id AND boh.valid_to IS NULL
		WHERE hs.created_by_leaflab_user_id = $1
		  AND hs.valid_to IS NULL
		  AND (hs.board_id IS NULL OR boh.board_owner_history_id IS NOT NULL)
		  AND (hs.region_id IS NULL OR rg.owner_leaflab_user_id = $1)
		ORDER BY hs.household_share_id
	`, ownerUserID)
	if err != nil {
		return nil, fmt.Errorf("list household shares by owner %d: %w", ownerUserID, err)
	}
	defer rows.Close()

	out := make([]SharedByMeRow, 0)
	for rows.Next() {
		var (
			row        SharedByMeRow
			targetKind string
		)
		if err := rows.Scan(&row.HouseholdShareID, &targetKind, &row.TargetID, &row.TargetName,
			&row.BoardID, &row.BoardName, &row.SharedWithDisplayName, &row.Since); err != nil {
			return nil, fmt.Errorf("scan household share by owner: %w", err)
		}
		row.ShareKind = shareKindHousehold
		row.TargetKind = targetKind
		row.RecipientDisplayName = row.SharedWithDisplayName
		row.Access = householdShareAccess(targetKind)
		row.ViewOnly = row.Access == sharedAccessView
		out = append(out, row)
	}
	return out, rows.Err()
}

// householdShareAccess is how far a household share lets its household go: a
// shared board can be helped run (M17-07), a shared location is view only.
func householdShareAccess(targetKind string) string {
	if targetKind == shareTargetLocation {
		return sharedAccessView
	}
	return sharedAccessHelpRun
}

func shareKindToProto(kind string) pb.ShareKind {
	if kind == shareKindHousehold {
		return pb.ShareKind_SHARE_KIND_HOUSEHOLD
	}
	return pb.ShareKind_SHARE_KIND_FRIEND
}

func shareTargetKindToProto(kind string) pb.ShareTargetKind {
	if kind == shareTargetLocation {
		return pb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION
	}
	return pb.ShareTargetKind_SHARE_TARGET_KIND_BOARD
}

func sharedAccessToProto(access string) pb.SharedAccess {
	if access == sharedAccessHelpRun {
		return pb.SharedAccess_SHARED_ACCESS_HELP_RUN
	}
	return pb.SharedAccess_SHARED_ACCESS_VIEW
}

func (s *LeafLabAPIServer) logShareRefusal(ctx context.Context, reason string, boardID, callerID int64) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, "board share refused",
		"reason", reason, "board_id", boardID, "caller_leaflab_user_id", callerID)
}

// ShareBoard shares one board view-only with one verified recipient.
func (s *LeafLabAPIServer) ShareBoard(ctx context.Context, req *pb.ShareBoardRequest) (*pb.ShareBoardResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseSharingWrite(ctx); err != nil {
		return nil, err
	}
	store, err := s.sharingStore()
	if err != nil {
		return nil, err
	}
	if err := s.requireExistingBoard(ctx, req.GetBoardId()); err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	ownerID, owned, err := s.repo.GetCurrentBoardOwner(ctx, req.GetBoardId())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board owner: %v", err)
	}
	if !owned {
		return nil, status.Errorf(codes.PermissionDenied, "board %d is unowned -- claim it before writing to it", req.GetBoardId())
	}
	if ownerID != callerID {
		if member, merr := s.callerHoldsHouseholdBoard(ctx, callerID, req.GetBoardId()); merr != nil {
			return nil, merr
		} else if member {
			return nil, ownerOnlyRefusal("share the board")
		}
		return nil, status.Error(codes.PermissionDenied, "caller does not own this board")
	}

	email := strings.TrimSpace(req.GetRecipientEmail())
	recipient, err := store.FindShareRecipientByEmail(ctx, email)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "find share recipient: %v", err)
	}
	switch {
	case recipient.Matches == 0:
		s.logShareRefusal(ctx, "no_account", req.GetBoardId(), callerID)
		return nil, status.Error(codes.InvalidArgument, shareRecipientRefusalMessage)
	case recipient.Matches > 1:
		s.logShareRefusal(ctx, "several_accounts", req.GetBoardId(), callerID)
		return nil, status.Error(codes.InvalidArgument, shareRecipientRefusalMessage)
	case !recipient.Verified:
		s.logShareRefusal(ctx, "unverified_email", req.GetBoardId(), callerID)
		return nil, status.Error(codes.InvalidArgument, shareRecipientRefusalMessage)
	}

	share, err := store.CreateBoardShare(ctx, req.GetBoardId(), recipient.UserID, callerID)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotBoardOwner):
			return nil, status.Error(codes.PermissionDenied, "caller does not own this board")
		case errors.Is(err, ErrBoardShareAlreadyOpen):
			return nil, status.Error(codes.AlreadyExists, "this board is already shared with that account")
		default:
			return nil, status.Errorf(codes.Internal, "create board share: %v", err)
		}
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "board shared",
			"board_id", req.GetBoardId(), "board_share_id", share.BoardShareID,
			"recipient_leaflab_user_id", recipient.UserID, "caller_leaflab_user_id", callerID)
	}
	return &pb.ShareBoardResponse{
		BoardShareId: share.BoardShareID,
		Since:        timestamppb.New(share.ValidFrom),
	}, nil
}

// EndBoardShare withdraws a share or removes a share granted to the caller.
func (s *LeafLabAPIServer) EndBoardShare(ctx context.Context, req *pb.EndBoardShareRequest) (*pb.EndBoardShareResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseSharingWrite(ctx); err != nil {
		return nil, err
	}
	store, err := s.sharingStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if err := store.EndBoardShare(ctx, req.GetBoardShareId(), callerID); err != nil {
		if errors.Is(err, ErrBoardShareNotFound) {
			if refusal := s.memberBoardShareEndRefusal(ctx, callerID, store, req.GetBoardShareId()); refusal != nil {
				return nil, refusal
			}
			return nil, status.Errorf(codes.NotFound, "board share %d not found", req.GetBoardShareId())
		}
		return nil, status.Errorf(codes.Internal, "end board share: %v", err)
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "board share ended",
			"board_share_id", req.GetBoardShareId(), "ender_leaflab_user_id", callerID)
	}
	return &pb.EndBoardShareResponse{}, nil
}

// ShareWithHousehold shares one owned board or location with the caller's own
// household. Only the item's owner may share it and the caller must be in a
// household; web sign-in only, so admins, API tokens and agent credentials
// gain nothing.
func (s *LeafLabAPIServer) ShareWithHousehold(ctx context.Context, req *pb.ShareWithHouseholdRequest) (*pb.ShareWithHouseholdResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseWebOnlyCall(ctx, householdShareWebOnlyRefusalMessage); err != nil {
		return nil, err
	}
	store, err := s.householdShareStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}

	var target HouseholdShareTarget
	switch t := req.GetTarget().(type) {
	case *pb.ShareWithHouseholdRequest_BoardId:
		target.BoardID = t.BoardId
	case *pb.ShareWithHouseholdRequest_RegionId:
		target.RegionID = t.RegionId
	}

	share, err := store.CreateHouseholdShare(ctx, target, callerID)
	if err != nil {
		switch {
		case errors.Is(err, ErrHouseholdShareTargetInvalid):
			return nil, status.Error(codes.InvalidArgument, "name one board or one location to share with your household")
		case errors.Is(err, ErrNotInHousehold):
			return nil, status.Error(codes.FailedPrecondition, "create or join a household before sharing with it")
		case errors.Is(err, ErrNotBoardOwner):
			if member, merr := s.callerHoldsHouseholdBoard(ctx, callerID, target.BoardID); merr != nil {
				return nil, merr
			} else if member {
				return nil, ownerOnlyRefusal("share the board")
			}
			return nil, status.Error(codes.PermissionDenied, "caller does not own this board")
		case errors.Is(err, ErrNotRegionOwner):
			if target.RegionID != 0 {
				ans, aerr := s.repo.Access(ctx, callerID, Thing{Kind: ThingRegion, ID: target.RegionID})
				if aerr != nil {
					return nil, status.Errorf(codes.Internal, "check region access: %v", aerr)
				}
				if ans.MaySee && ans.Grant != nil && ans.Grant.Kind == GrantHouseholdLocation {
					return nil, ownerOnlyRefusal("share the location")
				}
			}
			return nil, status.Error(codes.PermissionDenied, "caller does not own this location")
		case errors.Is(err, ErrHouseholdShareAlreadyOpen):
			return nil, status.Error(codes.AlreadyExists, "this item is already shared with your household")
		default:
			return nil, status.Errorf(codes.Internal, "create household share: %v", err)
		}
	}
	if s.logger != nil {
		boardID, regionID := int64(0), int64(0)
		if share.BoardID != nil {
			boardID = *share.BoardID
		}
		if share.RegionID != nil {
			regionID = *share.RegionID
		}
		s.logger.InfoContext(ctx, "item shared with household",
			"household_share_id", share.HouseholdShareID,
			"household_id", share.HouseholdID,
			"board_id", boardID,
			"region_id", regionID,
			"caller_leaflab_user_id", callerID)
	}
	return &pb.ShareWithHouseholdResponse{
		HouseholdShareId: share.HouseholdShareID,
		Since:            timestamppb.New(share.ValidFrom),
	}, nil
}

// EndHouseholdShare withdraws one open household share of the caller's own
// board or location. Any other caller gets the same NotFound as an unknown
// share id.
func (s *LeafLabAPIServer) EndHouseholdShare(ctx context.Context, req *pb.EndHouseholdShareRequest) (*pb.EndHouseholdShareResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseWebOnlyCall(ctx, householdShareWebOnlyRefusalMessage); err != nil {
		return nil, err
	}
	store, err := s.householdShareStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if err := store.EndHouseholdShare(ctx, req.GetHouseholdShareId(), callerID); err != nil {
		if errors.Is(err, ErrHouseholdShareNotFound) {
			if refusal := s.memberHouseholdShareEndRefusal(ctx, callerID, store, req.GetHouseholdShareId()); refusal != nil {
				return nil, refusal
			}
			return nil, status.Errorf(codes.NotFound, "household share %d not found", req.GetHouseholdShareId())
		}
		return nil, status.Errorf(codes.Internal, "end household share: %v", err)
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "household share ended",
			"household_share_id", req.GetHouseholdShareId(), "ender_leaflab_user_id", callerID)
	}
	return &pb.EndHouseholdShareResponse{}, nil
}

// ListShares lists shares granted to and by the caller.
func (s *LeafLabAPIServer) ListShares(ctx context.Context, _ *pb.ListSharesRequest) (*pb.ListSharesResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.sharingStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	if callerID == 0 {
		return &pb.ListSharesResponse{}, nil
	}

	withRecipient, err := store.ListSharesWithRecipient(ctx, callerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list shares with me: %v", err)
	}
	byOwner, err := store.ListSharesByOwner(ctx, callerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list shares by me: %v", err)
	}

	resp := &pb.ListSharesResponse{
		SharedWithMe: make([]*pb.SharedWithMeShare, 0, len(withRecipient)),
		SharedByMe:   make([]*pb.SharedByMeShare, 0, len(byOwner)),
	}
	for _, row := range withRecipient {
		resp.SharedWithMe = append(resp.SharedWithMe, &pb.SharedWithMeShare{
			BoardShareId:     row.BoardShareID,
			BoardId:          row.BoardID,
			BoardName:        row.BoardName,
			OwnerDisplayName: row.OwnerDisplayName,
			ViewOnly:         row.ViewOnly,
			Since:            timestamppb.New(row.Since),
			ShareKind:        shareKindToProto(row.ShareKind),
			TargetKind:       shareTargetKindToProto(row.TargetKind),
			TargetId:         row.TargetID,
			TargetName:       row.TargetName,
			HouseholdShareId: row.HouseholdShareID,
			Access:           sharedAccessToProto(row.Access),
		})
	}
	for _, row := range byOwner {
		resp.SharedByMe = append(resp.SharedByMe, &pb.SharedByMeShare{
			BoardShareId:          row.BoardShareID,
			BoardId:               row.BoardID,
			BoardName:             row.BoardName,
			RecipientDisplayName:  row.RecipientDisplayName,
			ViewOnly:              row.ViewOnly,
			Since:                 timestamppb.New(row.Since),
			ShareKind:             shareKindToProto(row.ShareKind),
			TargetKind:            shareTargetKindToProto(row.TargetKind),
			TargetId:              row.TargetID,
			TargetName:            row.TargetName,
			HouseholdShareId:      row.HouseholdShareID,
			Access:                sharedAccessToProto(row.Access),
			SharedWithDisplayName: row.SharedWithDisplayName,
		})
	}
	return resp, nil
}
