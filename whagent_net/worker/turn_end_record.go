package main

import (
	"context"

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
	return ""
}

// turnEndCauseForCap maps a cap trip to its record label, one per
// guardrail: events.CauseTurnCap, events.CauseSpendCap (CAP_KIND_COST) or
// events.CauseToolIterationCap.
func turnEndCauseForCap(kind session.CapKind) events.RecordCause {
	return ""
}

// logTurnEndRecord emits the turn-end record for a committed terminal
// event in. Session state follows from in.EventType: capped for
// EventTypeCapped, failed for EventTypeFailure. onBehalfOf is the
// session's on_behalf_of subject, read by the activity.
func logTurnEndRecord(ctx context.Context, in CommitTerminalEventInput, onBehalfOf session.Subject) {
}
