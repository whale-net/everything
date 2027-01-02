package store

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// AdmitTestCallInput is what the operator's start form carries.
type AdmitTestCallInput struct {
	ID                  uuid.UUID
	Direction           string
	Tester              Identity
	StartedBy           Identity
	WhagentNetSessionID string
	RoundName           string
	StartKey            string
	RingSeconds         int
	MaxSeconds          int
	RequestedAt         time.Time
	Limits              DailyLimits
}

// AdmitTestCall runs the one admission step in a single transaction: it
// refuses, or creates the call with its reservation. A repeated StartKey
// returns the call already created.
func (s *Store) AdmitTestCall(ctx context.Context, in AdmitTestCallInput) (TestCall, error) {
	return TestCall{}, ErrNotImplemented
}

// GetTestCall returns one call, or ErrNotFound.
func (s *Store) GetTestCall(ctx context.Context, id uuid.UUID) (TestCall, error) {
	return TestCall{}, ErrNotImplemented
}

// ClaimTestCallDial marks the dial as claimed. It returns false if a dial
// was already claimed for the call.
func (s *Store) ClaimTestCallDial(ctx context.Context, id uuid.UUID, at time.Time) (bool, error) {
	return false, ErrNotImplemented
}

// SetTestCallState moves a call to state, stamping the matching time column
// and, for ended, the outcome and reason.
func (s *Store) SetTestCallState(ctx context.Context, id uuid.UUID, state CallState, at time.Time, outcome *Outcome, reason *string) error {
	return ErrNotImplemented
}

// SetTestCallTwilio records Twilio's id and status beside the call.
func (s *Store) SetTestCallTwilio(ctx context.Context, id uuid.UUID, sid, status *string) error {
	return ErrNotImplemented
}

// SetLiveState writes the live state of a call as it changes.
func (s *Store) SetLiveState(ctx context.Context, live LiveState) error {
	return ErrNotImplemented
}
