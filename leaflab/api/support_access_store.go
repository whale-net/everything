package main

import (
	"context"
	"errors"
	"time"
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

var errSupportAccessNotImplemented = errors.New("support access is not implemented")

// Create starts one support access for adminUserID targeting targetUserID.
func (r *Repository) Create(ctx context.Context, adminUserID, targetUserID int64, reason string) (SupportAccess, error) {
	return SupportAccess{}, errSupportAccessNotImplemented
}

// End records an early end of an active support access.
func (r *Repository) End(ctx context.Context, accessID, adminUserID int64) error {
	return errSupportAccessNotImplemented
}

// Get returns one support access by id.
func (r *Repository) Get(ctx context.Context, accessID int64) (SupportAccess, bool, error) {
	return SupportAccess{}, false, errSupportAccessNotImplemented
}

// Active returns the admin's currently active support access, if any.
func (r *Repository) Active(ctx context.Context, adminUserID int64, now time.Time) (SupportAccess, bool, error) {
	return SupportAccess{}, false, errSupportAccessNotImplemented
}

// RecordView records an item viewed under an access; repeats add nothing.
func (r *Repository) RecordView(ctx context.Context, accessID int64, kind SupportViewKind, itemID int64, name string) error {
	return errSupportAccessNotImplemented
}

// ListTrail returns the target user's own support trail, newest first.
func (r *Repository) ListTrail(ctx context.Context, targetUserID int64) ([]SupportTrailEntry, error) {
	return nil, errSupportAccessNotImplemented
}

// LastOpened returns when the target user last opened their support trail.
func (r *Repository) LastOpened(ctx context.Context, targetUserID int64) (time.Time, bool, error) {
	return time.Time{}, false, errSupportAccessNotImplemented
}

// MarkOpened records the target user's last opening of their support trail.
func (r *Repository) MarkOpened(ctx context.Context, targetUserID int64, at time.Time) error {
	return errSupportAccessNotImplemented
}
