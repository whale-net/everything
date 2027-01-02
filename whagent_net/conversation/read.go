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
	if user.ID == "" || strings.TrimSpace(user.Issuer) == "" || strings.TrimSpace(user.Subject) == "" {
		return Conversation{}, ErrNotLinked
	}
	if c.rpc == nil || c.cfg.Store == nil {
		return Conversation{}, ErrUnavailable
	}
	rec, found, err := c.cfg.Store.Get(ctx, user.ID)
	if err != nil {
		c.logReadUnavailable(ctx, user, "", status.Code(err))
		return Conversation{}, ErrUnavailable
	}
	if !found || rec.SessionID == "" || rec.Issuer != user.Issuer || rec.Subject != user.Subject {
		// No conversation for this identity: read nothing. The next send
		// starts one.
		return Conversation{Turn: TurnComplete}, nil
	}
	sess, err := c.getSession(ctx, rec.SessionID)
	if status.Code(err) == codes.NotFound {
		// The session no longer exists; the next send replaces it.
		return Conversation{Turn: TurnComplete, Replaced: rec.Replaced}, nil
	}
	if err != nil {
		c.logReadUnavailable(ctx, user, rec.SessionID, status.Code(err))
		return Conversation{}, ErrUnavailable
	}
	evs, err := c.readTranscriptAll(ctx, rec.SessionID)
	if err != nil {
		c.logReadUnavailable(ctx, user, rec.SessionID, status.Code(err))
		return Conversation{}, ErrUnavailable
	}
	msgs := transcriptReadMessages(evs)
	return Conversation{
		Messages: msgs,
		Turn:     latestTurnState(evs, msgs, rec.LatestTurn, sess.GetState()),
		Replaced: rec.Replaced,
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
	latest := stored
	for _, ev := range evs {
		if ev.GetTurn() > latest {
			latest = ev.GetTurn()
		}
	}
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
func (c *Client) logReadUnavailable(ctx context.Context, user User, sessionID string, code codes.Code) {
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
