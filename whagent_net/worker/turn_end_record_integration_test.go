//go:build integration

// Turn-end operational record (a024244c, worker half) through the real
// CommitTerminalEvent activity against Postgres: the record follows the
// commit and reads on_behalf_of from the session row. See
// //whagent_net/session:session_integration_test's BUILD comment for why
// this file only builds under the "integration" tag (requires Docker) and
// is excluded from `bazel test //...`.
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// turnEndIntegLogCapture keeps every slog record the activity emits.
type turnEndIntegLogCapture struct {
	mu      sync.Mutex
	entries []turnEndIntegLogEntry
}

// turnEndIntegLogEntry is one captured slog record.
type turnEndIntegLogEntry struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

func (c *turnEndIntegLogCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *turnEndIntegLogCapture) Handle(_ context.Context, r slog.Record) error {
	e := turnEndIntegLogEntry{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	r.Attrs(func(a slog.Attr) bool {
		e.attrs[a.Key] = a.Value.String()
		return true
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, e)
	return nil
}

func (c *turnEndIntegLogCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *turnEndIntegLogCapture) WithGroup(string) slog.Handler      { return c }

// turnEndRecords returns only the turn-end records among the captures.
func (c *turnEndIntegLogCapture) turnEndRecords() []turnEndIntegLogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []turnEndIntegLogEntry
	for _, e := range c.entries {
		if e.attrs[events.AttrRecord] == events.RecordTurnEnd {
			out = append(out, e)
		}
	}
	return out
}

// captureTurnEndIntegLogs swaps slog's default logger for a capture until
// the test ends.
func captureTurnEndIntegLogs(t *testing.T) *turnEndIntegLogCapture {
	t.Helper()
	c := &turnEndIntegLogCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(c))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return c
}

// TestTurnEndRecord_CommitTerminalEvent_LogsAfterCommitWithSessionSubject
// proves the activity emits one record per capped or failed terminal
// event, with the session's on_behalf_of identity, and that seeded error
// text in the payload never reaches the log.
func TestTurnEndRecord_CommitTerminalEvent_LogsAfterCommitWithSessionSubject(t *testing.T) {
	const seeded = "SEEDED-PROVIDER-ERROR-91bc"

	tests := []struct {
		name      string
		eventType string
		cause     events.RecordCause
		wantLevel slog.Level
		wantState session.Status
	}{
		{"failed", events.EventTypeFailure, events.CauseRetryExhausted, slog.LevelError, session.StatusFailed},
		{"capped", events.EventTypeCapped, events.CauseTurnCap, slog.LevelInfo, session.StatusCapped},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store, _ := newTestStore(t)
			sess := newTestSessionRow(t, ctx, store)
			capture := captureTurnEndIntegLogs(t)

			payload := json.RawMessage(`{"error_category":"retryable","error_detail":"` + seeded + `"}`)
			a := &Activities{Store: store}
			_, err := a.CommitTerminalEvent(ctx, CommitTerminalEventInput{
				SessionID: sess.SessionID,
				Turn:      4,
				EventType: tc.eventType,
				Payload:   payload,
				Cause:     tc.cause,
			})
			require.NoError(t, err)

			recs := capture.turnEndRecords()
			require.Len(t, recs, 1, "one committed terminal event must emit exactly one turn-end record")
			r := recs[0]
			assert.Equal(t, tc.wantLevel, r.level)
			assert.Equal(t, sess.SessionID.String(), r.attrs[events.AttrSessionID])
			assert.Equal(t, "4", r.attrs[events.AttrTurn])
			assert.Equal(t, string(tc.cause), r.attrs[events.AttrCause])
			assert.Equal(t, string(tc.wantState), r.attrs[events.AttrSessionState])
			assert.Equal(t, sess.OnBehalfOf.Iss, r.attrs[events.AttrUserIss])
			assert.Equal(t, sess.OnBehalfOf.Sub, r.attrs[events.AttrUserSub])
			for _, e := range capture.entries {
				assert.NotContains(t, e.msg, seeded)
				for k, v := range e.attrs {
					assert.NotContains(t, v, seeded, "attribute %q must not carry error text", k)
				}
			}
		})
	}
}

// TestTurnEndRecord_CommitTerminalEvent_CappedWithUsage_LogsOnce covers the
// usage-carrying commit branch (a capped turn that also records usage),
// which emits the record through a different return path.
func TestTurnEndRecord_CommitTerminalEvent_CappedWithUsage_LogsOnce(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)
	// Usage rows need an open agent assignment on the session.
	def := savedDefinition(t, ctx, store, session.AgentDefinition{MaxTurns: 10, MaxCostUSD: 100})
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	capture := captureTurnEndIntegLogs(t)

	cost := llm.CostUSD(250000) // $0.25 in micro-dollars
	a := &Activities{Store: store}
	_, err := a.CommitTerminalEvent(ctx, CommitTerminalEventInput{
		SessionID: sess.SessionID,
		Turn:      2,
		EventType: events.EventTypeCapped,
		Payload:   json.RawMessage(`{"cap_kind":"cost"}`),
		Cause:     events.CauseSpendCap,
		Usage: &TerminalTurnUsage{
			Model: "test-model",
			Usage: llm.UsageReport{ProviderCostUSD: &cost},
		},
	})
	require.NoError(t, err)

	recs := capture.turnEndRecords()
	require.Len(t, recs, 1)
	assert.Equal(t, events.CauseSpendCap, events.RecordCause(recs[0].attrs[events.AttrCause]))
	assert.Equal(t, string(session.StatusCapped), recs[0].attrs[events.AttrSessionState])
}

// TestTurnEndRecord_CommitTerminalEvent_StatusChange_LogsNothing: only the
// capped and failure terminal events are turn-end records; a status-change
// event commits without one.
func TestTurnEndRecord_CommitTerminalEvent_StatusChange_LogsNothing(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)
	capture := captureTurnEndIntegLogs(t)

	a := &Activities{Store: store}
	_, err := a.CommitTerminalEvent(ctx, CommitTerminalEventInput{
		SessionID: sess.SessionID,
		Turn:      1,
		EventType: events.StatusChangeEventType(string(session.StatusDone)),
		Payload:   json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	assert.Empty(t, capture.turnEndRecords())
}
