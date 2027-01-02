package store

import (
	"context"
	"fmt"
	"time"
)

// ListOpenCalls returns every call that is still open: requested, dialling,
// ringing, live or may still be live.
func (s *Store) ListOpenCalls(ctx context.Context) ([]TestCall, error) {
	return s.listCalls(ctx, `SELECT `+callColumns+` FROM test_call
		WHERE state IN (`+openCallStates+`)
		ORDER BY requested_at, id`)
}

// OpenCallForTester returns the tester's open call, or ErrNotFound when the
// tester has none. A tester has at most one.
func (s *Store) OpenCallForTester(ctx context.Context, tester Identity) (TestCall, error) {
	c, err := scanTestCall(s.pool.QueryRow(ctx, `SELECT `+callColumns+` FROM test_call
		WHERE acted_for_iss = $1 AND acted_for_sub = $2 AND state IN (`+openCallStates+`)`,
		tester.Iss, tester.Sub))
	if err != nil {
		return TestCall{}, notFound(err)
	}
	return c, nil
}

// ListExpiredDialledCalls returns every dialled call that is not ended and
// whose ring time plus maximum length has passed since it was requested. Such
// a call cannot still be live.
func (s *Store) ListExpiredDialledCalls(ctx context.Context, now time.Time) ([]TestCall, error) {
	return s.listCalls(ctx, `SELECT `+callColumns+` FROM test_call
		WHERE state <> 'ended' AND dial_claimed_at IS NOT NULL
		  AND requested_at + ((ring_seconds + max_seconds) * interval '1 second') <= $1
		ORDER BY requested_at, id`, now)
}

// ListUnclosedSessionCalls returns ended calls whose whagent-net session has
// not been confirmed as closed, oldest end first.
func (s *Store) ListUnclosedSessionCalls(ctx context.Context, limit int) ([]TestCall, error) {
	return s.listCalls(ctx, `SELECT `+callColumns+` FROM test_call
		WHERE state = 'ended' AND NOT session_closed AND whagent_net_session_id <> ''
		ORDER BY ended_at, id
		LIMIT $1`, limit)
}

// ListDialledCallsAwaitingPrice returns dialled calls with no reported line
// charge: calls that are still open, and calls that ended at or after since.
// The sweep fills in the other charge parts and fetches the line charge Twilio
// reports late.
func (s *Store) ListDialledCallsAwaitingPrice(ctx context.Context, since time.Time, limit int) ([]TestCall, error) {
	return s.listCalls(ctx, `SELECT `+callColumns+` FROM test_call tc
		WHERE twilio_call_sid IS NOT NULL
		  AND (ended_at IS NULL OR ended_at >= $1)
		  AND NOT EXISTS (
		      SELECT 1 FROM test_call_charge ch
		      WHERE ch.call_id = tc.id AND ch.part = 'line' AND ch.status = 'reported')
		ORDER BY requested_at, id
		LIMIT $2`, since, limit)
}

// ListTestCalls returns every test call, newest first, for the operator page.
func (s *Store) ListTestCalls(ctx context.Context) ([]TestCall, error) {
	return s.listCalls(ctx, `SELECT `+callColumns+` FROM test_call
		ORDER BY requested_at DESC, id DESC`)
}

// listCalls runs a query selecting callColumns and reads every row.
func (s *Store) listCalls(ctx context.Context, query string, args ...any) ([]TestCall, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("calling/store: list calls: %w", err)
	}
	defer rows.Close()

	var out []TestCall
	for rows.Next() {
		c, err := scanTestCall(rows)
		if err != nil {
			return nil, fmt.Errorf("calling/store: scan call: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calling/store: list calls: %w", err)
	}
	return out, nil
}
