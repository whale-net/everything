package conversation

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// sendTrace is what a send learned about its session, for the operational
// record on a send that is not accepted.
type sendTrace struct {
	sessionID string
	state     string
}

// Send appends in as the user's next turn on their private conversation.
// Every outcome comes back in the Result; a send that is not accepted writes
// one operational record.
func (c *Client) Send(ctx context.Context, user User, in Input) Result {
	res, tr := c.send(ctx, user, in)
	if res.Outcome != OutcomeAccepted {
		c.logNotAccepted(ctx, user, res, tr)
	}
	return res
}

// send checks the send before the hook, then reserves and delivers. Release
// runs once when an allowed send is not accepted.
func (c *Client) send(ctx context.Context, user User, in Input) (Result, sendTrace) {
	if !c.configured(user) {
		return Result{Outcome: OutcomeMisconfigured, Cause: CauseMisconfigured}, sendTrace{}
	}
	if len(in.HostContext) > MaxHostContextBytes || !utf8.ValidString(in.HostContext) {
		return Result{Outcome: OutcomeInvalidInput, Cause: CauseInvalidInput}, sendTrace{}
	}
	reservation, err := c.cfg.Hook.Reserve(ctx, user)
	if err != nil {
		// Fail closed. A reservation that errored was not allowed, so there is
		// nothing to release.
		return Result{Outcome: OutcomeHookRefused, Cause: CauseHookRefused}, sendTrace{}
	}
	if !reservation.Allowed {
		return Result{Outcome: OutcomeHookRefused, RetryAt: reservation.RetryAt, Cause: CauseHookRefused}, sendTrace{}
	}
	res, tr := c.deliver(ctx, user, in)
	if res.Outcome != OutcomeAccepted {
		c.cfg.Hook.Release(context.WithoutCancel(ctx), user)
	}
	return res, tr
}

// configured reports whether the client can act for user: a wired client,
// store and hook, an agent to start from, and a linked identity.
func (c *Client) configured(user User) bool {
	return c.rpc != nil && c.cfg.Store != nil && c.cfg.Hook != nil &&
		c.cfg.AgentID != "" && user.ID != "" &&
		strings.TrimSpace(user.Issuer) != "" && strings.TrimSpace(user.Subject) != ""
}

// deliver sends the turn on the user's session and records it as the latest
// accepted turn.
func (c *Client) deliver(ctx context.Context, user User, in Input) (Result, sendTrace) {
	sessionID, replaced, tr, refusal := c.resolve(ctx, user)
	if refusal != nil {
		return *refusal, tr
	}
	// An empty host context is no context: omit the field rather than send "".
	var hostContext *string
	if in.HostContext != "" {
		hostContext = &in.HostContext
	}
	resp, err := c.rpc.SendTurn(ctx, &whagentpb.SendTurnRequest{
		SessionId:   sessionID,
		Input:       in.Text,
		HostContext: hostContext,
	})
	if err != nil {
		// A replaced session is stored even when this send is refused.
		res, failed := c.sendFailure(ctx, tr, err)
		res.Replaced = replaced
		return res, failed
	}
	// The turn is accepted whatever happens to the record, so a store failure
	// is logged, not returned. Use a context that survives caller cancellation.
	c.recordTurn(context.WithoutCancel(ctx), user, sessionID, resp.GetTurn())
	return Result{Outcome: OutcomeAccepted, Turn: resp.GetTurn(), Replaced: replaced}, sendTrace{sessionID: sessionID}
}

// resolve returns the session the send goes to. It holds the user's store
// lock while it reads and writes the record, so concurrent first messages
// start one session. A non-nil refusal means nothing may be sent.
func (c *Client) resolve(ctx context.Context, user User) (sessionID string, replaced bool, tr sendTrace, refusal *Result) {
	unlock, err := c.cfg.Store.Lock(ctx, user.ID)
	if err != nil {
		return "", false, tr, &Result{Outcome: OutcomeUnavailable, Cause: CauseUnavailable}
	}
	defer unlock()

	rec, found, err := c.cfg.Store.Get(ctx, user.ID)
	if err != nil {
		return "", false, tr, &Result{Outcome: OutcomeUnavailable, Cause: CauseUnavailable}
	}
	if found && (rec.SessionID == "" || rec.Issuer != user.Issuer || rec.Subject != user.Subject) {
		// No session, or another identity's conversation: never read or write
		// it. This send starts the user's own.
		found = false
	}
	if found {
		sess, err := c.getSession(ctx, rec.SessionID)
		tr = sendTrace{sessionID: rec.SessionID, state: stateLabel(sess.GetState())}
		switch {
		case status.Code(err) == codes.NotFound:
			found, replaced = false, true
		case err != nil:
			return "", false, tr, &Result{Outcome: OutcomeUnavailable, Cause: CauseUnavailable}
		case sess.GetCapKind() == whagentpb.CapKind_CAP_KIND_COST:
			// A spend cap keeps the session: replacing it would reset the cap.
			return "", false, tr, &Result{Outcome: OutcomeRefused, Cause: CauseSpendCap}
		case isEndedState(sess.GetState()):
			found, replaced = false, true
		case !sess.GetPrivateSessions():
			// Fail closed: a non-private session gets no text or context, and is
			// cleared so it is not kept as the user's conversation.
			c.clearRecord(ctx, user)
			return "", false, tr, &Result{Outcome: OutcomeMisconfigured, Cause: CauseMisconfigured}
		}
	}
	if !found {
		sess, err := c.startSession(ctx, user)
		tr = sendTrace{sessionID: sess.GetSessionId(), state: stateLabel(sess.GetState())}
		if err != nil || tr.sessionID == "" {
			return "", false, tr, &Result{Outcome: OutcomeUnavailable, Cause: CauseUnavailable}
		}
		if !sess.GetPrivateSessions() {
			// Not stored as the user's conversation.
			return "", false, tr, &Result{Outcome: OutcomeMisconfigured, Cause: CauseMisconfigured}
		}
		rec = Record{SessionID: tr.sessionID, Issuer: user.Issuer, Subject: user.Subject, Replaced: replaced}
		if err := c.cfg.Store.Put(ctx, user.ID, rec); err != nil {
			return "", false, tr, &Result{Outcome: OutcomeUnavailable, Cause: CauseUnavailable}
		}
	}
	return rec.SessionID, replaced, tr, nil
}

// clearRecord stores an empty record for user, so the next send starts a new
// session. It runs under the user's lock; it survives caller cancellation so
// the clear is not lost.
func (c *Client) clearRecord(ctx context.Context, user User) {
	if err := c.cfg.Store.Put(context.WithoutCancel(ctx), user.ID, Record{}); err != nil {
		// The refusal stands: the next send checks the session again.
		c.log.LogAttrs(ctx, slog.LevelError, "conversation record not cleared",
			slog.String(events.AttrUserIss, user.Issuer),
			slog.String(events.AttrUserSub, user.Subject),
		)
	}
}

// startSession starts a session for the user's identity.
func (c *Client) startSession(ctx context.Context, user User) (*whagentpb.Session, error) {
	resp, err := c.rpc.StartSession(ctx, &whagentpb.StartSessionRequest{
		AgentId: c.cfg.AgentID,
		OnBehalfOf: &whagentpb.Subject{
			Iss:  user.Issuer,
			Sub:  user.Subject,
			Kind: whagentpb.SubjectKind_SUBJECT_KIND_HUMAN,
		},
	})
	if err != nil {
		return nil, err
	}
	return resp.GetSession(), nil
}

// getSession reads a session's current state.
func (c *Client) getSession(ctx context.Context, sessionID string) (*whagentpb.Session, error) {
	resp, err := c.rpc.GetSession(ctx, &whagentpb.GetSessionRequest{SessionId: sessionID})
	if err != nil {
		return nil, err
	}
	return resp.GetSession(), nil
}

// sendFailure classifies a SendTurn error. The turn was not accepted, so the
// session is kept; the next send replaces it if it has ended.
func (c *Client) sendFailure(ctx context.Context, tr sendTrace, err error) (Result, sendTrace) {
	code := status.Code(err)
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		code == codes.Unavailable || code == codes.DeadlineExceeded || code == codes.Canceled {
		return Result{Outcome: OutcomeUnavailable, Cause: CauseUnavailable}, tr
	}
	if code == codes.FailedPrecondition {
		// The session ended under the send. A spend cap is named on the session.
		sess, gerr := c.getSession(ctx, tr.sessionID)
		if gerr != nil {
			return Result{Outcome: OutcomeUnavailable, Cause: CauseUnavailable}, tr
		}
		tr.state = stateLabel(sess.GetState())
		if sess.GetCapKind() == whagentpb.CapKind_CAP_KIND_COST {
			return Result{Outcome: OutcomeRefused, Cause: CauseSpendCap}, tr
		}
	}
	return Result{Outcome: OutcomeRefused, Cause: CauseRefused}, tr
}

// recordTurn stores turn as the session's latest accepted turn, keeping the
// highest seen, since concurrent sends can finish in either order. An
// accepted turn also clears Replaced.
func (c *Client) recordTurn(ctx context.Context, user User, sessionID string, turn int32) {
	unlock, err := c.cfg.Store.Lock(ctx, user.ID)
	if err != nil {
		c.logTurnNotRecorded(ctx, sessionID, turn)
		return
	}
	defer unlock()
	rec, found, err := c.cfg.Store.Get(ctx, user.ID)
	if err != nil {
		c.logTurnNotRecorded(ctx, sessionID, turn)
		return
	}
	if !found || rec.SessionID != sessionID || (turn <= rec.LatestTurn && !rec.Replaced) {
		return
	}
	if turn > rec.LatestTurn {
		rec.LatestTurn = turn
	}
	rec.Replaced = false
	if err := c.cfg.Store.Put(ctx, user.ID, rec); err != nil {
		c.logTurnNotRecorded(ctx, sessionID, turn)
	}
}

// logTurnNotRecorded reports an accepted turn the store did not record.
func (c *Client) logTurnNotRecorded(ctx context.Context, sessionID string, turn int32) {
	c.log.LogAttrs(ctx, slog.LevelError, "conversation turn not recorded",
		slog.String(events.AttrSessionID, sessionID),
		slog.Int(events.AttrTurn, int(turn)),
	)
}

// logNotAccepted writes the operational record for a send that was not
// accepted. It never carries message, host context, reply or error text.
func (c *Client) logNotAccepted(ctx context.Context, user User, res Result, tr sendTrace) {
	level := slog.LevelError
	switch res.Cause {
	case CauseHookRefused, CauseSpendCap, CauseInvalidInput:
		level = slog.LevelInfo
	case CauseRefused:
		level = slog.LevelWarn
	}
	attrs := []slog.Attr{
		slog.String(events.AttrRecord, events.RecordSendNotAccepted),
		slog.String(events.AttrCause, string(res.Cause)),
		slog.String(events.AttrUserIss, user.Issuer),
		slog.String(events.AttrUserSub, user.Subject),
	}
	if tr.sessionID != "" {
		attrs = append(attrs, slog.String(events.AttrSessionID, tr.sessionID))
	}
	if tr.state != "" {
		attrs = append(attrs, slog.String(events.AttrSessionState, tr.state))
	}
	c.log.LogAttrs(ctx, level, "conversation send not accepted", attrs...)
}

// isEndedState reports whether a session is finished and will take no turns.
func isEndedState(state whagentpb.SessionState) bool {
	switch state {
	case whagentpb.SessionState_SESSION_STATE_DONE,
		whagentpb.SessionState_SESSION_STATE_STOPPED,
		whagentpb.SessionState_SESSION_STATE_FAILED,
		whagentpb.SessionState_SESSION_STATE_CAPPED,
		whagentpb.SessionState_SESSION_STATE_EXPIRED:
		return true
	}
	return false
}

// stateLabel names a session state in the worker's session status vocabulary,
// or "" when the state is unset.
func stateLabel(state whagentpb.SessionState) string {
	switch state {
	case whagentpb.SessionState_SESSION_STATE_RUNNING:
		return "running"
	case whagentpb.SessionState_SESSION_STATE_AWAITING_INPUT:
		return "awaiting_input"
	case whagentpb.SessionState_SESSION_STATE_DONE:
		return "done"
	case whagentpb.SessionState_SESSION_STATE_STOPPED:
		return "stopped"
	case whagentpb.SessionState_SESSION_STATE_FAILED:
		return "failed"
	case whagentpb.SessionState_SESSION_STATE_CAPPED:
		return "capped"
	case whagentpb.SessionState_SESSION_STATE_EXPIRED:
		return "expired"
	}
	return ""
}
