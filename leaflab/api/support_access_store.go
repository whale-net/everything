package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// supportAccessDuration is how long a support access lasts from its start.
const supportAccessDuration = 60 * time.Minute

// SupportMetadataKey is the incoming gRPC metadata key a web UI support view
// attaches to ask for a support-access widening. A request without it is
// never widened.
const SupportMetadataKey = "x-leaflab-support-access"

// SupportViewKind names the kind of item recorded as viewed under a support
// access. It matches support_access_view.view_kind's allowed values.
type SupportViewKind string

const (
	SupportViewBoard    SupportViewKind = "board"
	SupportViewSensor   SupportViewKind = "sensor"
	SupportViewLocation SupportViewKind = "location"
)

// ErrSupportAccessNotFound is returned when a support access id does not
// exist, belongs to another admin, or is no longer active.
var ErrSupportAccessNotFound = errors.New("support access not found")

// ErrSupportAccessReasonRequired is returned when a support access is started
// without a reason.
var ErrSupportAccessReasonRequired = errors.New("support access reason is required")

// SupportAccess is one recorded support access from an admin to a target
// user's content. Ended rows are kept; EndedAt is nil while still active.
type SupportAccess struct {
	SupportAccessID   int64
	AdminUserID       int64
	AdminDisplayName  string
	TargetUserID      int64
	TargetDisplayName string
	Reason            string
	StartedAt         time.Time
	ExpiresAt         time.Time
	EndedAt           *time.Time
}

// Active reports whether the access has neither ended nor expired at now.
func (a SupportAccess) Active(now time.Time) bool {
	return a.EndedAt == nil && now.Before(a.ExpiresAt)
}

// SupportAccessView is one item viewed during a support access. Name is the
// item's name as it was when viewed.
type SupportAccessView struct {
	Kind     SupportViewKind
	ItemID   int64
	Name     string
	ViewedAt time.Time
}

// SupportTrailEntry is one support access with everything viewed under it.
type SupportTrailEntry struct {
	Access SupportAccess
	Views  []SupportAccessView
}

// SupportUser is one account offered by FindSupportUsers.
type SupportUser struct {
	UserID      int64
	DisplayName string
	Email       string
}

// SupportAccessStore is the persistence surface for audited support access.
type SupportAccessStore interface {
	Create(ctx context.Context, adminUserID, targetUserID int64, reason string) (SupportAccess, error)
	End(ctx context.Context, accessID, adminUserID int64) error
	Get(ctx context.Context, accessID int64) (SupportAccess, bool, error)
	Active(ctx context.Context, adminUserID int64, now time.Time) (SupportAccess, bool, error)
	RecordView(ctx context.Context, accessID int64, kind SupportViewKind, itemID int64, name string) error
	ListTrail(ctx context.Context, targetUserID int64) ([]SupportTrailEntry, error)
	LastOpened(ctx context.Context, targetUserID int64) (time.Time, bool, error)
	MarkOpened(ctx context.Context, targetUserID int64, at time.Time) error
}

const supportAccessSelect = `
	SELECT sa.support_access_id, sa.admin_leaflab_user_id,
	       COALESCE(NULLIF(au.display_name, ''), NULLIF(au.preferred_username, ''), ''),
	       sa.target_leaflab_user_id,
	       COALESCE(NULLIF(tu.display_name, ''), NULLIF(tu.preferred_username, ''), ''),
	       sa.reason, sa.started_at, sa.expires_at, e.ended_at
	FROM support_access sa
	JOIN leaflab_user au ON au.leaflab_user_id = sa.admin_leaflab_user_id
	JOIN leaflab_user tu ON tu.leaflab_user_id = sa.target_leaflab_user_id
	LEFT JOIN support_access_end e ON e.support_access_id = sa.support_access_id
`

func scanSupportAccess(row pgx.Row) (SupportAccess, error) {
	var a SupportAccess
	err := row.Scan(&a.SupportAccessID, &a.AdminUserID, &a.AdminDisplayName,
		&a.TargetUserID, &a.TargetDisplayName, &a.Reason,
		&a.StartedAt, &a.ExpiresAt, &a.EndedAt)
	return a, err
}

// Create starts one support access for adminUserID targeting targetUserID.
func (r *Repository) Create(ctx context.Context, adminUserID, targetUserID int64, reason string) (SupportAccess, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return SupportAccess{}, ErrSupportAccessReasonRequired
	}
	var id int64
	err := r.db.QueryRow(ctx, `
		INSERT INTO support_access
			(admin_leaflab_user_id, target_leaflab_user_id, reason, expires_at)
		VALUES ($1, $2, $3, NOW() + INTERVAL '60 minutes')
		RETURNING support_access_id
	`, adminUserID, targetUserID, reason).Scan(&id)
	if err != nil {
		return SupportAccess{}, fmt.Errorf("create support access for admin %d: %w", adminUserID, err)
	}
	a, found, err := r.Get(ctx, id)
	if err != nil {
		return SupportAccess{}, err
	}
	if !found {
		return SupportAccess{}, fmt.Errorf("support access %d missing after insert", id)
	}
	return a, nil
}

// End records an early end of an active support access.
func (r *Repository) End(ctx context.Context, accessID, adminUserID int64) error {
	tag, err := r.db.Exec(ctx, `
		INSERT INTO support_access_end (support_access_id)
		SELECT sa.support_access_id
		FROM support_access sa
		WHERE sa.support_access_id = $1
		  AND sa.admin_leaflab_user_id = $2
		  AND sa.expires_at > NOW()
		ON CONFLICT (support_access_id) DO NOTHING
	`, accessID, adminUserID)
	if err != nil {
		return fmt.Errorf("end support access %d: %w", accessID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrSupportAccessNotFound
	}
	return nil
}

// Get returns one support access by id.
func (r *Repository) Get(ctx context.Context, accessID int64) (SupportAccess, bool, error) {
	a, err := scanSupportAccess(r.db.QueryRow(ctx, supportAccessSelect+`
		WHERE sa.support_access_id = $1
	`, accessID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SupportAccess{}, false, nil
	}
	if err != nil {
		return SupportAccess{}, false, fmt.Errorf("get support access %d: %w", accessID, err)
	}
	return a, true, nil
}

// Active returns the admin's currently active support access, if any.
func (r *Repository) Active(ctx context.Context, adminUserID int64, now time.Time) (SupportAccess, bool, error) {
	a, err := scanSupportAccess(r.db.QueryRow(ctx, supportAccessSelect+`
		WHERE sa.admin_leaflab_user_id = $1
		  AND sa.expires_at > $2
		  AND e.support_access_id IS NULL
		ORDER BY sa.support_access_id DESC
		LIMIT 1
	`, adminUserID, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return SupportAccess{}, false, nil
	}
	if err != nil {
		return SupportAccess{}, false, fmt.Errorf("get active support access for admin %d: %w", adminUserID, err)
	}
	return a, true, nil
}

// RecordView records an item viewed under an access; repeats add nothing.
func (r *Repository) RecordView(ctx context.Context, accessID int64, kind SupportViewKind, itemID int64, name string) error {
	switch kind {
	case SupportViewBoard, SupportViewSensor, SupportViewLocation:
	default:
		return fmt.Errorf("record support view: unknown view kind %q", kind)
	}
	_, err := r.db.Exec(ctx, `
		INSERT INTO support_access_view (support_access_id, view_kind, item_id, name)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (support_access_id, view_kind, item_id) DO NOTHING
	`, accessID, string(kind), itemID, name)
	if err != nil {
		return fmt.Errorf("record support view %s %d for access %d: %w", kind, itemID, accessID, err)
	}
	return nil
}

// ListTrail returns the target user's own support trail, newest first.
func (r *Repository) ListTrail(ctx context.Context, targetUserID int64) ([]SupportTrailEntry, error) {
	rows, err := r.db.Query(ctx, supportAccessSelect+`
		WHERE sa.target_leaflab_user_id = $1
		ORDER BY sa.started_at DESC, sa.support_access_id DESC
	`, targetUserID)
	if err != nil {
		return nil, fmt.Errorf("list support trail for user %d: %w", targetUserID, err)
	}
	defer rows.Close()

	entries := make([]SupportTrailEntry, 0)
	index := map[int64]int{}
	for rows.Next() {
		a, err := scanSupportAccess(rows)
		if err != nil {
			return nil, fmt.Errorf("scan support trail for user %d: %w", targetUserID, err)
		}
		index[a.SupportAccessID] = len(entries)
		entries = append(entries, SupportTrailEntry{Access: a, Views: []SupportAccessView{}})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate support trail for user %d: %w", targetUserID, err)
	}

	vrows, err := r.db.Query(ctx, `
		SELECT v.support_access_id, v.view_kind, v.item_id, v.name, v.viewed_at
		FROM support_access_view v
		JOIN support_access sa ON sa.support_access_id = v.support_access_id
		WHERE sa.target_leaflab_user_id = $1
		ORDER BY sa.support_access_id DESC, v.viewed_at ASC, v.support_access_view_id ASC
	`, targetUserID)
	if err != nil {
		return nil, fmt.Errorf("list support trail views for user %d: %w", targetUserID, err)
	}
	defer vrows.Close()

	for vrows.Next() {
		var (
			accessID int64
			view     SupportAccessView
			kind     string
		)
		if err := vrows.Scan(&accessID, &kind, &view.ItemID, &view.Name, &view.ViewedAt); err != nil {
			return nil, fmt.Errorf("scan support trail view for user %d: %w", targetUserID, err)
		}
		view.Kind = SupportViewKind(kind)
		if i, ok := index[accessID]; ok {
			entries[i].Views = append(entries[i].Views, view)
		}
	}
	if err := vrows.Err(); err != nil {
		return nil, fmt.Errorf("iterate support trail views for user %d: %w", targetUserID, err)
	}
	return entries, nil
}

// LastOpened returns when the target user last opened their support trail.
func (r *Repository) LastOpened(ctx context.Context, targetUserID int64) (time.Time, bool, error) {
	var openedAt time.Time
	err := r.db.QueryRow(ctx, `
		SELECT opened_at FROM support_trail_opened
		WHERE target_leaflab_user_id = $1
	`, targetUserID).Scan(&openedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("get support trail opened for user %d: %w", targetUserID, err)
	}
	return openedAt, true, nil
}

// MarkOpened records the target user's last opening of their support trail.
func (r *Repository) MarkOpened(ctx context.Context, targetUserID int64, at time.Time) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO support_trail_opened (target_leaflab_user_id, opened_at)
		VALUES ($1, $2)
		ON CONFLICT (target_leaflab_user_id) DO UPDATE SET opened_at = EXCLUDED.opened_at
	`, targetUserID, at)
	if err != nil {
		return fmt.Errorf("mark support trail opened for user %d: %w", targetUserID, err)
	}
	return nil
}
