package conversation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// defaultFollowPoll is how often Follow re-reads the conversation when the
// stream cannot carry the reply.
const defaultFollowPoll = time.Second

// Follow waits until user's latest turn ends: a reply, a failure, or an ended
// session. It takes no session id. With no turn in flight it returns at once
// and opens no stream. Otherwise it follows the session through
// api.StreamEvents, closing that stream before it returns, and polls
// ReadTranscript when the stream is unavailable so the reply still arrives.
func (c *Client) Follow(ctx context.Context, user User) (TurnState, error) {
	sr, err := c.readSession(ctx, user, true)
	if err != nil {
		return "", err
	}
	if sr.conv.Turn != TurnPending {
		return sr.conv.Turn, nil
	}
	if state, ok := c.followStream(ctx, user, sr); ok {
		return state, nil
	}
	return c.followPoll(ctx, user)
}

// followStream follows sr's session from the end of its transcript until
// turn sr.latest ends. ok is false when the stream could not carry the answer:
// it did not open, failed, or ended first. The caller then polls.
func (c *Client) followStream(parent context.Context, user User, sr sessionRead) (TurnState, bool) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stream, err := c.rpc.StreamEvents(ctx, &whagentpb.StreamEventsRequest{
		SessionId: sr.sessionID,
		FromSeq:   sr.nextSeq,
	})
	if err != nil {
		c.logStreamFallback(parent, user, sr.sessionID, status.Code(err))
		return "", false
	}
	for {
		ev, err := stream.Recv()
		if err != nil {
			// A stream that ends with the session, or with the caller, needs
			// no fallback. The poll reads the final state or returns the cancel.
			if !errors.Is(err, io.EOF) && parent.Err() == nil {
				c.logStreamFallback(parent, user, sr.sessionID, status.Code(err))
			}
			return "", false
		}
		if state, ended := turnEnd(ev, sr.latest); ended {
			return state, true
		}
	}
}

// followPoll re-reads the conversation until its latest turn is no longer
// pending, or ctx ends.
func (c *Client) followPoll(ctx context.Context, user User) (TurnState, error) {
	every := c.pollEvery
	if every <= 0 {
		every = defaultFollowPoll
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		sr, err := c.readSession(ctx, user, false)
		switch {
		case errors.Is(err, ErrNotLinked):
			return "", err
		case err == nil && sr.conv.Turn != TurnPending:
			return sr.conv.Turn, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-t.C:
		}
	}
}

// turnEnd reports whether ev ends turn: its assistant reply, or a failure.
func turnEnd(ev *whagentpb.TranscriptEvent, turn int32) (TurnState, bool) {
	if ev.GetTurn() != turn {
		return "", false
	}
	if isTurnFailureEvent(ev) {
		return TurnFailed, true
	}
	for _, m := range transcriptReadMessages([]*whagentpb.TranscriptEvent{ev}) {
		if m.Role == "assistant" {
			return TurnComplete, true
		}
	}
	return "", false
}

// logStreamFallback reports that Follow polls because the stream could not
// carry the reply. It carries no message or reply text.
func (c *Client) logStreamFallback(ctx context.Context, user User, sessionID string, code codes.Code) {
	c.log.LogAttrs(ctx, slog.LevelWarn, "conversation stream unavailable, polling",
		slog.String(events.AttrCause, string(events.CauseUnavailable)),
		slog.String(events.AttrUserIss, user.Issuer),
		slog.String(events.AttrUserSub, user.Subject),
		slog.String(events.AttrSessionID, sessionID),
		slog.String("grpc_code", code.String()),
	)
}
