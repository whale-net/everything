package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// maxCallSeconds is the longest call Twilio will be asked for.
const maxCallSeconds = 600

// callColumns lists test_call's columns in scanTestCall's order.
const callColumns = `id, direction, acted_for_iss, acted_for_sub, payer_iss, payer_sub,
	started_by_iss, started_by_sub, whagent_net_session_id, round_name, start_key,
	ring_seconds, max_seconds, reserved_seconds, day_utc, requested_at,
	dial_claimed_at, ringing_at, picked_up_at, ended_at, state, outcome, reason,
	session_closed, twilio_call_sid, twilio_status`

// openCallStates are the states in which a tester's call still counts as live.
const openCallStates = `'requested', 'dialling', 'ringing', 'live', 'may_still_be_live'`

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
	if err := validateAdmission(in); err != nil {
		return TestCall{}, err
	}

	var out TestCall
	err := s.withAdmissionLock(ctx, func(tx pgx.Tx) error {
		existing, err := scanTestCall(tx.QueryRow(ctx,
			`SELECT `+callColumns+` FROM test_call WHERE start_key = $1`, in.StartKey))
		switch {
		case err == nil:
			if existing.ActedFor != in.Tester {
				return ErrStartKeyUsed
			}
			out = existing
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("calling/store: read start key: %w", err)
		}

		var stopped bool
		if err := tx.QueryRow(ctx, `SELECT stopped FROM stop_switch WHERE id = 1`).Scan(&stopped); err != nil {
			return fmt.Errorf("calling/store: read stop switch: %w", err)
		}
		if stopped {
			return ErrCallingStopped
		}

		var hasEntry bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM tester_entry
			WHERE tester_iss = $1 AND tester_sub = $2 AND ended_at IS NULL)`,
			in.Tester.Iss, in.Tester.Sub).Scan(&hasEntry); err != nil {
			return fmt.Errorf("calling/store: read tester entry: %w", err)
		}
		if !hasEntry {
			return ErrNoTesterEntry
		}

		var hasOpen bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM test_call
			WHERE acted_for_iss = $1 AND acted_for_sub = $2 AND state IN (`+openCallStates+`))`,
			in.Tester.Iss, in.Tester.Sub).Scan(&hasOpen); err != nil {
			return fmt.Errorf("calling/store: read open calls: %w", err)
		}
		if hasOpen {
			return ErrTesterHasOpenCall
		}

		day := in.RequestedAt.UTC().Format(time.DateOnly)
		var todayCalls, todayReserved int64
		if err := tx.QueryRow(ctx, `
			SELECT count(*), COALESCE(SUM(reserved_seconds), 0)::bigint
			FROM test_call WHERE day_utc = $1::date`, day).Scan(&todayCalls, &todayReserved); err != nil {
			return fmt.Errorf("calling/store: read daily totals: %w", err)
		}
		reserved := int64(in.RingSeconds + in.MaxSeconds)
		if todayCalls+1 > int64(in.Limits.MaxCalls) {
			return ErrDailyCallLimit
		}
		if todayReserved+reserved > int64(in.Limits.MaxReservedSeconds) {
			return ErrDailyMinuteLimit
		}

		row := tx.QueryRow(ctx, `
			INSERT INTO test_call (
				id, direction, acted_for_iss, acted_for_sub, payer_iss, payer_sub,
				started_by_iss, started_by_sub, whagent_net_session_id, round_name,
				start_key, ring_seconds, max_seconds, reserved_seconds, day_utc,
				requested_at, state)
			VALUES ($1, $2, $3, $4, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12,
				$13::date, $14, 'requested')
			RETURNING `+callColumns,
			in.ID, in.Direction, in.Tester.Iss, in.Tester.Sub,
			in.StartedBy.Iss, in.StartedBy.Sub, in.WhagentNetSessionID, in.RoundName,
			in.StartKey, in.RingSeconds, in.MaxSeconds, reserved, day, in.RequestedAt)
		created, err := scanTestCall(row)
		if err != nil {
			return fmt.Errorf("calling/store: insert test call: %w", err)
		}
		out = created
		return nil
	})
	if err != nil {
		return TestCall{}, err
	}
	return out, nil
}

// validateAdmission refuses a start whose record could not be made complete.
func validateAdmission(in AdmitTestCallInput) error {
	switch {
	case in.Limits.MaxCalls <= 0 || in.Limits.MaxReservedSeconds <= 0:
		return ErrLimitNotSet
	case in.RingSeconds <= 0 || in.MaxSeconds < 1 || in.MaxSeconds > maxCallSeconds:
		return ErrInvalidTiming
	case in.ID == uuid.Nil, in.Direction == "", in.StartKey == "", in.RoundName == "",
		in.RequestedAt.IsZero(),
		in.Tester.Iss == "", in.Tester.Sub == "", in.StartedBy.Iss == "", in.StartedBy.Sub == "":
		return ErrIncompleteRecord
	}
	return nil
}

// GetTestCall returns one call, or ErrNotFound.
func (s *Store) GetTestCall(ctx context.Context, id uuid.UUID) (TestCall, error) {
	c, err := scanTestCall(s.pool.QueryRow(ctx,
		`SELECT `+callColumns+` FROM test_call WHERE id = $1`, id))
	if err != nil {
		return TestCall{}, notFound(err)
	}
	return c, nil
}

// SetSessionID sets the call's whagent-net session id while it is empty and
// the call has not been dialled. The same id again is a no-op.
func (s *Store) SetSessionID(ctx context.Context, callID uuid.UUID, sessionID string) error {
	if sessionID == "" {
		return ErrSessionIDEmpty
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE test_call SET whagent_net_session_id = $2
		WHERE id = $1 AND dial_claimed_at IS NULL AND whagent_net_session_id = ''`,
		callID, sessionID)
	if err != nil {
		return fmt.Errorf("calling/store: set session id: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}

	// No row moved: the call is missing, already dialled, or already set.
	var current string
	var dialled bool
	if err := s.pool.QueryRow(ctx, `
		SELECT whagent_net_session_id, dial_claimed_at IS NOT NULL
		FROM test_call WHERE id = $1`, callID).Scan(&current, &dialled); err != nil {
		return notFound(err)
	}
	switch {
	case dialled:
		return ErrSessionIDAfterDial
	case current == sessionID:
		return nil
	default:
		return ErrSessionIDAlreadySet
	}
}

// ClaimTestCallDial marks the dial as claimed. It returns false if a dial
// was already claimed for the call, and ErrSessionIDEmpty if the call has no
// whagent-net session id yet, so no dial can be claimed for a record that is
// not complete.
func (s *Store) ClaimTestCallDial(ctx context.Context, id uuid.UUID, at time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE test_call SET dial_claimed_at = $2, state = 'dialling'
		WHERE id = $1 AND state = 'requested' AND dial_claimed_at IS NULL
		  AND whagent_net_session_id <> ''`, id, at)
	if err != nil {
		return false, fmt.Errorf("calling/store: claim dial: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}

	// No row moved: the call is missing or already claimed, or it has no
	// session id yet.
	var sessionID string
	var claimed bool
	if err := s.pool.QueryRow(ctx, `
		SELECT whagent_net_session_id, dial_claimed_at IS NOT NULL
		FROM test_call WHERE id = $1`, id).Scan(&sessionID, &claimed); err != nil {
		return false, notFound(err)
	}
	if sessionID == "" && !claimed {
		return false, ErrSessionIDEmpty
	}
	return false, nil
}

// SetTestCallState moves a call to state, stamping the matching time column
// and, for ended, the outcome and reason.
func (s *Store) SetTestCallState(ctx context.Context, id uuid.UUID, state CallState, at time.Time, outcome *Outcome, reason *string) error {
	var outcomeText *string
	if outcome != nil {
		o := string(*outcome)
		outcomeText = &o
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE test_call SET
			state = $2,
			ringing_at = CASE WHEN $2 = 'ringing' THEN $3 ELSE ringing_at END,
			picked_up_at = CASE WHEN $2 = 'live' THEN $3 ELSE picked_up_at END,
			ended_at = CASE WHEN $2 = 'ended' THEN $3 ELSE ended_at END,
			outcome = CASE WHEN $2 = 'ended' THEN $4 ELSE outcome END,
			reason = CASE WHEN $2 = 'ended' THEN $5 ELSE reason END
		WHERE id = $1 AND state <> 'ended'`,
		id, string(state), at, outcomeText, reason)
	if err != nil {
		return fmt.Errorf("calling/store: set call state: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}

	// No row moved: the call is missing, already ended, or unchanged.
	var ended bool
	if err := s.pool.QueryRow(ctx,
		`SELECT state = 'ended' FROM test_call WHERE id = $1`, id).Scan(&ended); err != nil {
		return notFound(err)
	}
	if ended {
		return ErrCallEnded
	}
	return fmt.Errorf("calling/store: call %s not moved to %s", id, state)
}

// SetTestCallTwilio records Twilio's id and status beside the call. A nil
// value leaves the stored one as it is.
func (s *Store) SetTestCallTwilio(ctx context.Context, id uuid.UUID, sid, status *string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE test_call SET
			twilio_call_sid = COALESCE($2, twilio_call_sid),
			twilio_status = COALESCE($3, twilio_status)
		WHERE id = $1`, id, sid, status)
	if err != nil {
		return fmt.Errorf("calling/store: set twilio ids: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetTestCallSessionClosed records that the whagent-net session for the call
// has been closed.
func (s *Store) SetTestCallSessionClosed(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE test_call SET session_closed = TRUE WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("calling/store: set session closed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetLiveState reads the live state of a call, or ErrNotFound.
func (s *Store) GetLiveState(ctx context.Context, callID uuid.UUID) (LiveState, error) {
	var live LiveState
	err := s.pool.QueryRow(ctx, `
		SELECT call_id, live_session_id, opening_done, must_end_by, updated_at
		FROM test_call_live WHERE call_id = $1`, callID).Scan(
		&live.CallID, &live.LiveSessionID, &live.OpeningDone, &live.MustEndBy, &live.UpdatedAt)
	if err != nil {
		return LiveState{}, notFound(err)
	}
	return live, nil
}

// SetLiveState writes the live state of a call as it changes.
func (s *Store) SetLiveState(ctx context.Context, live LiveState) error {
	if live.CallID == uuid.Nil || live.MustEndBy.IsZero() {
		return ErrIncompleteRecord
	}
	updated := live.UpdatedAt
	if updated.IsZero() {
		updated = time.Now()
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO test_call_live (call_id, live_session_id, opening_done, must_end_by, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (call_id) DO UPDATE SET
			live_session_id = EXCLUDED.live_session_id,
			opening_done = EXCLUDED.opening_done,
			must_end_by = EXCLUDED.must_end_by,
			updated_at = EXCLUDED.updated_at`,
		live.CallID, live.LiveSessionID, live.OpeningDone, live.MustEndBy, updated)
	if err != nil {
		return fmt.Errorf("calling/store: set live state: %w", err)
	}
	return nil
}

// scanTestCall reads one row selected with callColumns.
func scanTestCall(row pgx.Row) (TestCall, error) {
	var c TestCall
	var state string
	var outcome *string
	err := row.Scan(
		&c.ID, &c.Direction, &c.ActedFor.Iss, &c.ActedFor.Sub, &c.Payer.Iss, &c.Payer.Sub,
		&c.StartedBy.Iss, &c.StartedBy.Sub, &c.WhagentNetSessionID, &c.RoundName, &c.StartKey,
		&c.RingSeconds, &c.MaxSeconds, &c.ReservedSeconds, &c.DayUTC, &c.RequestedAt,
		&c.DialClaimedAt, &c.RingingAt, &c.PickedUpAt, &c.EndedAt, &state, &outcome, &c.Reason,
		&c.SessionClosed, &c.TwilioCallSID, &c.TwilioStatus,
	)
	if err != nil {
		return TestCall{}, err
	}
	c.State = CallState(state)
	if outcome != nil {
		o := Outcome(*outcome)
		c.Outcome = &o
	}
	return c, nil
}
