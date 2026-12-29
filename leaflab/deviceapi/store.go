package main

import (
	"context"
	"errors"
	"time"
)

// ErrRefused is returned for every enrolment refusal (bad code, ownership
// conflict) so the HTTP layer cannot leak which check failed.
var ErrRefused = errors.New("enrolment refused")

// Store is the persistence seam for the device API.
type Store interface {
	// Enrol applies the ownership rule and, on success, performs the board,
	// owner, credential and code-consumption writes in one transaction.
	// Authenticate resolves a device's current credential; ErrRefused when
	// the credential is unknown, revoked, superseded or for another device.
	Authenticate(ctx context.Context, deviceID, credential string) error
	// RegisterReplacement stores replacement as the device's one pending
	// credential, overwriting an earlier one; ErrRefused unless current is the
	// device's current credential.
	RegisterReplacement(ctx context.Context, deviceID, current, replacement string) error
	// CurrentOffer returns the device's current firmware offer (dev or approved
	// release), or nil.
	CurrentOffer(ctx context.Context, deviceID string) (*Offer, error)
	Enrol(ctx context.Context, req EnrolRequest, now time.Time) (boardID int64, err error)
}

// Offer is a board's current firmware offer. Location is a durable
// storage key; it is turned into a short-lived URL before it leaves the service.
type Offer struct {
	Build    int64
	SHA256   string
	Size     int64
	Location string
}
