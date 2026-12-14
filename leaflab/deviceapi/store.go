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
	Enrol(ctx context.Context, req EnrolRequest, now time.Time) (boardID int64, err error)
}
