package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// TurnState is the state of a user's latest accepted turn.
type TurnState string

const (
	// TurnPending means the latest turn is accepted and has no reply yet.
	TurnPending TurnState = "pending"
	// TurnComplete means the latest turn has a reply, or there is no turn.
	TurnComplete TurnState = "complete"
	// TurnFailed means the latest turn was capped or errored with no reply.
	TurnFailed TurnState = "failed"
)

// ErrUnavailable means whagent-net could not be read. Read never returns an
// empty Conversation in its place.
var ErrUnavailable = errors.New("conversation: whagent-net unavailable")

// ErrNotLinked means the user has no linked issuer and subject, so Read
// reads nothing.
var ErrNotLinked = errors.New("conversation: user has no linked identity")

// Message is one user or assistant message in a conversation. Host context is
// never a message.
type Message struct {
	Turn int32
	// Role is "user" or "assistant".
	Role string
	Text string
}

// Conversation is a user's conversation as the host may show it.
type Conversation struct {
	Messages []Message
	// Turn is the state of the latest accepted turn.
	Turn TurnState
	// Replaced is true when the user's session was replaced by a fresh one
	// and no turn has been accepted on the new one yet.
	Replaced bool
}

// Read returns user's conversation: the messages, the latest turn's state and
// Replaced. It takes no session id; the session comes from the user's Store
// record only. Read does not write the record, so Replaced holds until the
// next accepted turn clears it.
func (c *Client) Read(ctx context.Context, user User) (Conversation, error) {
	sr, err := c.readSession(ctx, user, true)
	return sr.conv, err
}

// sessionRead is a user's conversation and where it stands on whagent-net.
type sessionRead struct {
	conv Conversation
	// sessionID is the user's session; empty when there is none.
	sessionID string
	// latest is the latest accepted turn, stored or in the transcript.
	latest int32
	// nextSeq is the seq after the transcript's last event, zero when it is empty.
	nextSeq int64
}

// readSession does Read's work and keeps the session and transcript position
// Follow needs. report is false when a failed read must not be logged, so a
// poll during an outage does not flood the log.
func (c *Client) readSession(ctx context.Context, user User, report bool) (sessionRead, error) {
	if user.ID == "" || strings.TrimSpace(user.Issuer) == "" || strings.TrimSpace(user.Subject) == "" {
		return sessionRead{}, ErrNotLinked
	}
	if c.rpc == nil || c.cfg.Store == nil {
		return sessionRead{}, ErrUnavailable
	}
	rec, found, err := c.cfg.Store.Get(ctx, user.ID)
	if err != nil {
		c.logReadUnavailable(ctx, user, "", status.Code(err), report)
		return sessionRead{}, ErrUnavailable
	}
	if !found || rec.SessionID == "" || rec.Issuer != user.Issuer || rec.Subject != user.Subject {
		// No conversation for this identity: read nothing. The next send
		// starts one.
		return sessionRead{conv: Conversation{Turn: TurnComplete}}, nil
	}
	sess, err := c.getSession(ctx, rec.SessionID)
	if status.Code(err) == codes.NotFound {
		// The session no longer exists; the next send replaces it.
		return sessionRead{conv: Conversation{Turn: TurnComplete, Replaced: rec.Replaced}}, nil
	}
	if err != nil {
		c.logReadUnavailable(ctx, user, rec.SessionID, status.Code(err), report)
		return sessionRead{}, ErrUnavailable
	}
	evs, err := c.readTranscriptAll(ctx, rec.SessionID)
	if err != nil {
		c.logReadUnavailable(ctx, user, rec.SessionID, status.Code(err), report)
		return sessionRead{}, ErrUnavailable
	}
	msgs := transcriptReadMessages(evs)
	return sessionRead{
		conv: Conversation{
			Messages: msgs,
			Turn:     latestTurnState(evs, msgs, rec.LatestTurn, sess.GetState()),
			Replaced: rec.Replaced,
		},
		sessionID: rec.SessionID,
		latest:    latestTurn(evs, rec.LatestTurn),
		nextSeq:   nextSeqAfter(evs),
	}, nil
}

// readTranscriptAll pages through sessionID's transcript from the start.
func (c *Client) readTranscriptAll(ctx context.Context, sessionID string) ([]*whagentpb.TranscriptEvent, error) {
	var all []*whagentpb.TranscriptEvent
	var fromSeq int64
	for {
		resp, err := c.rpc.ReadTranscript(ctx, &whagentpb.ReadTranscriptRequest{
			SessionId: sessionID,
			FromSeq:   fromSeq,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, resp.GetEvents()...)
		if len(resp.GetEvents()) == 0 || resp.GetNextFromSeq() <= fromSeq {
			return all, nil
		}
		fromSeq = resp.GetNextFromSeq()
	}
}

// transcriptReadMessages returns the user and assistant messages in evs, in
// order. Every other event type, host context included, is not a message.
func transcriptReadMessages(evs []*whagentpb.TranscriptEvent) []Message {
	var msgs []Message
	for _, ev := range evs {
		var role string
		switch ev.GetType() {
		case events.EventTypeUserMessage:
			role = "user"
		case events.EventTypeAssistantMessage:
			role = "assistant"
		default:
			continue
		}
		var payload struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal(ev.GetPayload(), &payload); err != nil {
			continue
		}
		// An assistant message with no text is not a reply.
		if role == "assistant" && payload.Content == "" {
			continue
		}
		msgs = append(msgs, Message{Turn: ev.GetTurn(), Role: role, Text: payload.Content})
	}
	return msgs
}

// latestTurnState names the state of the latest accepted turn. The latest
// turn is the stored accepted turn or a later one the transcript shows, so a
// turn accepted but not yet in the transcript reads as pending.
func latestTurnState(evs []*whagentpb.TranscriptEvent, msgs []Message, stored int32, state whagentpb.SessionState) TurnState {
	latest := latestTurn(evs, stored)
	if latest == 0 {
		return TurnComplete
	}
	for _, m := range msgs {
		if m.Turn == latest && m.Role == "assistant" {
			return TurnComplete
		}
	}
	for _, ev := range evs {
		if ev.GetTurn() == latest && isTurnFailureEvent(ev) {
			return TurnFailed
		}
	}
	// Without a reply, an ended session means the turn will get none.
	if isEndedState(state) {
		return TurnFailed
	}
	return TurnPending
}

// latestTurn is the latest accepted turn: the stored one or a later one the
// transcript shows.
func latestTurn(evs []*whagentpb.TranscriptEvent, stored int32) int32 {
	latest := stored
	for _, ev := range evs {
		if ev.GetTurn() > latest {
			latest = ev.GetTurn()
		}
	}
	return latest
}

// nextSeqAfter is the seq a stream starts from to see only events after evs.
func nextSeqAfter(evs []*whagentpb.TranscriptEvent) int64 {
	var next int64
	for _, ev := range evs {
		if ev.GetSeq()+1 > next {
			next = ev.GetSeq() + 1
		}
	}
	return next
}

// isTurnFailureEvent reports whether ev records a turn that ended without a
// reply: a failed or capped session, or an exhausted response contract.
func isTurnFailureEvent(ev *whagentpb.TranscriptEvent) bool {
	switch ev.GetType() {
	case events.EventTypeFailure, events.EventTypeCapped:
		return true
	case events.EventTypeResponseOutcome:
		return ev.GetResponseOutcome().GetFailure() != nil
	}
	return false
}

// logReadUnavailable reports a Read that could not reach whagent-net or the
// store. It carries no message or reply text.
func (c *Client) logReadUnavailable(ctx context.Context, user User, sessionID string, code codes.Code, report bool) {
	if !report {
		return
	}
	attrs := []slog.Attr{
		slog.String(events.AttrCause, string(events.CauseUnavailable)),
		slog.String(events.AttrUserIss, user.Issuer),
		slog.String(events.AttrUserSub, user.Subject),
		slog.String("grpc_code", code.String()),
	}
	if sessionID != "" {
		attrs = append(attrs, slog.String(events.AttrSessionID, sessionID))
	}
	c.log.LogAttrs(ctx, slog.LevelError, "conversation read unavailable", attrs...)
}
