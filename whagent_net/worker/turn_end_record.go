package main

import (
	"context"
	"errors"
	"log/slog"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/session"
)

// Turn-end operational record (a024244c): every turn that ends failed or
// capped emits one structured record, whether or not anyone reads the
// transcript. Fields are the shared events.Attr* keys: record
// (events.RecordTurnEnd), session id, turn, cause, session state, and the
// on_behalf_of user (iss + sub). Never message, context, reply or
// error-detail text.
//
// Emitted from the CommitTerminalEvent activity, after its commit, so a
// replayed workflow never repeats it. Levels (AGENTS.md): a cap trip is
// expected control flow, so INFO; a failed turn needs attention, so ERROR.

// turnEndCauseForError maps a failTurn cause to its record label:
// events.CauseRetryExhausted when Temporal's retry budget ran out,
// otherwise events.CauseError.
func turnEndCauseForError(err error) events.RecordCause {
	var activityErr *temporal.ActivityError
	if errors.As(err, &activityErr) && activityErr.RetryState() == enumspb.RETRY_STATE_MAXIMUM_ATTEMPTS_REACHED {
		return events.CauseRetryExhausted
	}
	return events.CauseError
}

// turnEndCauseForCap maps a cap trip to its record label, one per
// guardrail: events.CauseTurnCap, events.CauseSpendCap (CAP_KIND_COST) or
// events.CauseToolIterationCap. Returns "" for an unknown kind, which
// checkCaps never produces.
func turnEndCauseForCap(kind session.CapKind) events.RecordCause {
	switch kind {
	case session.CapKindTurns:
		return events.CauseTurnCap
	case session.CapKindCost:
		return events.CauseSpendCap
	case session.CapKindToolIterations:
		return events.CauseToolIterationCap
	}
	return ""
}

// logTurnEndRecord emits the turn-end record for a committed terminal
// event in. Session state follows from in.EventType: capped for
// EventTypeCapped, failed for EventTypeFailure. onBehalfOf is the
// session's on_behalf_of subject, read by the activity.
func logTurnEndRecord(ctx context.Context, in CommitTerminalEventInput, onBehalfOf session.Subject) {
	state := session.StatusCapped
	level := slog.LevelInfo
	msg := "turn ended capped"
	if in.EventType == events.EventTypeFailure {
		state = session.StatusFailed
		level = slog.LevelError
		msg = "turn ended failed"
	}
	slog.Log(ctx, level, msg,
		slog.String(events.AttrRecord, events.RecordTurnEnd),
		slog.String(events.AttrSessionID, in.SessionID.String()),
		slog.Int(events.AttrTurn, in.Turn),
		slog.String(events.AttrCause, string(in.Cause)),
		slog.String(events.AttrSessionState, string(state)),
		slog.String(events.AttrUserIss, onBehalfOf.Iss),
		slog.String(events.AttrUserSub, onBehalfOf.Sub),
	)
}

// recordTurnEnd reads the session's on_behalf_of subject and emits the
// turn-end record for a committed capped or failure event; any other
// event type is a no-op. A failed read logs at ERROR and does not fail
// the activity: the terminal event is already committed, and a retry
// would only put the session's terminal write at risk.
func (a *Activities) recordTurnEnd(ctx context.Context, in CommitTerminalEventInput) {
	if in.EventType != events.EventTypeCapped && in.EventType != events.EventTypeFailure {
		return
	}
	sess, err := a.Store.Sessions().GetByID(ctx, in.SessionID)
	if err != nil || sess == nil {
		slog.ErrorContext(ctx, "turn-end record skipped: session read failed",
			slog.String(events.AttrSessionID, in.SessionID.String()),
			slog.Any("err", err),
		)
		return
	}
	logTurnEndRecord(ctx, in, sess.OnBehalfOf)
}
