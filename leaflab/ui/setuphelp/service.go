package setuphelp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// User identifies the signed-in LeafLab user a setup-help call acts for.
type User struct {
	// LeafLabUserID is the local leaflab_user id; 0 means unresolved, and no
	// session or turn is started for an unresolved user.
	LeafLabUserID int64
	// OIDCSub is the user's Keycloak subject (leaflab_user.oidc_sub).
	OIDCSub string
	// OIDCIssuer is the issuer of OIDCSub, sent as on_behalf_of.iss.
	OIDCIssuer string
}

// AvailabilityState is setup help's state for one user.
type AvailabilityState string

const (
	// AvailabilityOn means a turn may be sent now.
	AvailabilityOn AvailabilityState = "on"
	// AvailabilityOff means the feature switch is off.
	AvailabilityOff AvailabilityState = "off"
	// AvailabilityOverLimit means the shared daily limit is reached; RetryAt
	// says when the user can try again.
	AvailabilityOverLimit AvailabilityState = "over-limit"
	// AvailabilityUnavailable means whagent-net is unreachable or
	// misconfigured.
	AvailabilityUnavailable AvailabilityState = "unavailable"
)

// Availability is what Availability(user) reports.
type Availability struct {
	State AvailabilityState
	// RetryAt is set when State is AvailabilityOverLimit.
	RetryAt time.Time
	// Reason names the cause for operator logs; carries no message text,
	// tool arguments or secrets.
	Reason string
}

// TurnState is the state of the user's current turn.
type TurnState string

const (
	TurnStatePending  TurnState = "pending"
	TurnStateComplete TurnState = "complete"
	TurnStateFailed   TurnState = "failed"
)

// Message is one message in a user's setup help conversation.
type Message struct {
	Turn int32
	// Role is "user" or "assistant".
	Role string
	Text string
}

// Conversation is the user's server-side conversation as Conversation
// returns it.
type Conversation struct {
	Messages  []Message
	TurnState TurnState
	// SessionReplaced is true when a finished or idle-expired whagent session
	// was replaced cleanly by a fresh one.
	SessionReplaced bool
}

// SendOutcome distinguishes Send's results: accepted, failed turn, switched
// off, over the daily limit, and unreachable/misconfigured service.
type SendOutcome string

const (
	SendAccepted    SendOutcome = "accepted"
	SendTurnFailed  SendOutcome = "turn-failed"
	SendOff         SendOutcome = "off"
	SendOverLimit   SendOutcome = "over-limit"
	SendUnavailable SendOutcome = "unavailable"
)

// SendResult is what Send(user, text) reports.
type SendResult struct {
	Outcome SendOutcome
	// RetryAt is set when Outcome is SendOverLimit.
	RetryAt time.Time
	// Reason names the cause for operator logs; carries no message text,
	// tool arguments or secrets.
	Reason string
}

// Cause labels used in Result.Reason, Availability.Reason and log records.
// None of them carries message text, tool arguments or secrets.
const (
	causeFeatureOff         = "feature_off"
	causeMissingIdentity    = "missing_identity"
	causeMisconfigured      = "whagent_misconfigured"
	causeUnreachable        = "whagent_unreachable"
	causeAuthFailed         = "whagent_auth_failed"
	causeMissingRole        = "missing_role"
	causeNotAllowlisted     = "not_allowlisted"
	causePermissionDenied   = "permission_denied"
	causeSessionNotFound    = "session_not_found"
	causeInvalidRequest     = "invalid_request"
	causeTurnFailed         = "whagent_turn_failed"
	causeCapped             = "whagent_turn_capped"
	causeOverLimit          = "over_limit"
	causeDatabaseError      = "database_error"
	causeCanceled           = "canceled"
	causeWhagentError       = "whagent_error"
	causeFailedPrecondition = "failed_precondition"
	causeQuotaExhausted     = "quota_exhausted"
)

// Service is the setup help backend. It reads and writes only the
// setup_help_conversation and setup_help_daily_usage tables (migration 041)
// plus leaflab_user; it calls whagent-net through WhagentClient.
type Service struct {
	cfg    Config
	pool   *pgxpool.Pool
	client *WhagentClient
	log    *slog.Logger
	now    func() time.Time

	failureMu     sync.Mutex
	failureLogged map[string]struct{}
}

// NewService builds the setup help backend from cfg, the UI's Postgres pool
// and the whagent-net client. A nil logger falls back to slog.Default.
func NewService(cfg Config, pool *pgxpool.Pool, client *WhagentClient, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	if cfg.DailyMessageLimit <= 0 {
		cfg.DailyMessageLimit = DefaultDailyMessageLimit
	}
	return &Service{
		cfg:           cfg,
		pool:          pool,
		client:        client,
		log:           log,
		now:           time.Now,
		failureLogged: make(map[string]struct{}),
	}
}

// Send starts or continues the user's own conversation, appending text as
// the next turn. The whagent session id is looked up from the user's
// identity, never accepted from the caller.
func (s *Service) Send(ctx context.Context, user User, text string) (SendResult, error) {
	if !s.cfg.Enabled {
		return SendResult{Outcome: SendOff, Reason: causeFeatureOff}, nil
	}
	if cause := s.userIdentityCause(user); cause != "" {
		s.logCause(ctx, slog.LevelWarn, "setup help send refused", cause, user.LeafLabUserID)
		return SendResult{Outcome: SendUnavailable, Reason: cause}, nil
	}
	if s.misconfigured() {
		s.logCause(ctx, slog.LevelError, "setup help send failed", causeMisconfigured, user.LeafLabUserID)
		return SendResult{Outcome: SendUnavailable, Reason: causeMisconfigured}, nil
	}

	ok, err := s.reserveDailySlot(ctx)
	if err != nil {
		s.logCause(ctx, slog.LevelError, "setup help usage check failed", causeDatabaseError, user.LeafLabUserID)
		return SendResult{Outcome: SendUnavailable, Reason: causeDatabaseError}, err
	}
	if !ok {
		s.logCause(ctx, slog.LevelInfo, "setup help daily limit reached", causeOverLimit, user.LeafLabUserID)
		return SendResult{
			Outcome: SendOverLimit,
			RetryAt: s.nextUTCMidnight(),
			Reason:  causeOverLimit,
		}, nil
	}

	row, cause, err := s.ensureActiveSession(ctx, user)
	if err != nil || cause != "" {
		s.releaseDailySlot(ctx)
		if err != nil {
			return SendResult{Outcome: SendUnavailable, Reason: causeDatabaseError}, err
		}
		return SendResult{Outcome: SendUnavailable, Reason: cause}, nil
	}

	turn, err := s.client.SendTurn(ctx, row.sessionID, text)
	if err != nil {
		code, cause := classifyWhagentError(err)
		if code == codes.NotFound {
			// Session disappeared between the check and the send; replace it
			// cleanly and send once on the fresh session.
			replaced, replaceCause, replaceErr := s.replaceConversationSession(ctx, user, true)
			if replaceErr != nil || replaceCause != "" {
				s.releaseDailySlot(ctx)
				if replaceErr != nil {
					return SendResult{Outcome: SendUnavailable, Reason: causeDatabaseError}, replaceErr
				}
				return SendResult{Outcome: SendUnavailable, Reason: replaceCause}, nil
			}
			row = replaced
			turn, err = s.client.SendTurn(ctx, row.sessionID, text)
			if err != nil {
				code, cause = classifyWhagentError(err)
			}
		}
		if err != nil {
			s.releaseDailySlot(ctx)
			s.logCause(ctx, slog.LevelError, "setup help turn failed", cause, user.LeafLabUserID,
				"grpc_code", code.String())
			if isUnavailableCode(code) {
				return SendResult{Outcome: SendUnavailable, Reason: cause}, nil
			}
			return SendResult{Outcome: SendTurnFailed, Reason: cause}, nil
		}
	}

	nextTurn := row.nextTurn + 1
	if turn > 0 && turn+1 > nextTurn {
		nextTurn = turn + 1
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE setup_help_conversation
		SET next_turn = $2, updated_at = NOW()
		WHERE leaflab_user_id = $1`, user.LeafLabUserID, nextTurn); err != nil {
		s.logCause(ctx, slog.LevelError, "setup help conversation update failed", causeDatabaseError, user.LeafLabUserID)
		return SendResult{Outcome: SendAccepted}, err
	}
	return SendResult{Outcome: SendAccepted}, nil
}

// Conversation loads the user's own conversation and its current turn state
// from whagent-net.
func (s *Service) Conversation(ctx context.Context, user User) (Conversation, error) {
	if !s.cfg.Enabled {
		return Conversation{TurnState: TurnStateComplete}, nil
	}
	if cause := s.userIdentityCause(user); cause != "" {
		s.logCause(ctx, slog.LevelWarn, "setup help conversation refused", cause, user.LeafLabUserID)
		return Conversation{}, fmt.Errorf("setup help conversation: %s", cause)
	}
	if s.misconfigured() {
		s.logCause(ctx, slog.LevelError, "setup help conversation failed", causeMisconfigured, user.LeafLabUserID)
		return Conversation{}, fmt.Errorf("setup help conversation: %s", causeMisconfigured)
	}

	row, err := s.loadConversationRow(ctx, user.LeafLabUserID)
	if err != nil {
		s.logCause(ctx, slog.LevelError, "setup help conversation load failed", causeDatabaseError, user.LeafLabUserID)
		return Conversation{}, fmt.Errorf("setup help conversation: %s", causeDatabaseError)
	}
	if row == nil {
		return Conversation{TurnState: TurnStateComplete}, nil
	}

	sess, err := s.client.GetSession(ctx, row.sessionID)
	if err != nil {
		code, cause := classifyWhagentError(err)
		if code == codes.NotFound {
			// The stored session no longer exists; mark it for clean
			// replacement on the next send.
			s.markSessionReplaced(ctx, user.LeafLabUserID)
			return Conversation{TurnState: TurnStateComplete, SessionReplaced: true}, nil
		}
		s.logCause(ctx, slog.LevelError, "setup help conversation failed", cause, user.LeafLabUserID,
			"grpc_code", code.String())
		return Conversation{}, fmt.Errorf("setup help conversation: %s", cause)
	}

	convo, err := s.readConversation(ctx, user, row, sess)
	if err != nil {
		return Conversation{}, err
	}
	if row.replaced {
		convo.SessionReplaced = true
		s.clearSessionReplaced(ctx, user.LeafLabUserID)
	}
	return convo, nil
}

// Availability reports whether setup help is on, off, over the shared daily
// limit (with the retry time), or unavailable.
func (s *Service) Availability(ctx context.Context, user User) (Availability, error) {
	if !s.cfg.Enabled {
		return Availability{State: AvailabilityOff, Reason: causeFeatureOff}, nil
	}
	if cause := s.userIdentityCause(user); cause != "" {
		s.logCause(ctx, slog.LevelWarn, "setup help unavailable", cause, user.LeafLabUserID)
		return Availability{State: AvailabilityUnavailable, Reason: cause}, nil
	}
	if s.misconfigured() {
		s.logCause(ctx, slog.LevelError, "setup help unavailable", causeMisconfigured, user.LeafLabUserID)
		return Availability{State: AvailabilityUnavailable, Reason: causeMisconfigured}, nil
	}

	usage, err := s.dailyUsage(ctx)
	if err != nil {
		s.logCause(ctx, slog.LevelError, "setup help usage check failed", causeDatabaseError, user.LeafLabUserID)
		return Availability{State: AvailabilityUnavailable, Reason: causeDatabaseError}, err
	}
	if usage >= s.cfg.DailyMessageLimit {
		return Availability{
			State:   AvailabilityOverLimit,
			RetryAt: s.nextUTCMidnight(),
			Reason:  causeOverLimit,
		}, nil
	}

	row, err := s.loadConversationRow(ctx, user.LeafLabUserID)
	if err != nil {
		s.logCause(ctx, slog.LevelError, "setup help conversation load failed", causeDatabaseError, user.LeafLabUserID)
		return Availability{State: AvailabilityUnavailable, Reason: causeDatabaseError}, err
	}
	if row != nil {
		if _, err := s.client.GetSession(ctx, row.sessionID); err != nil {
			code, cause := classifyWhagentError(err)
			if code != codes.NotFound {
				s.logCause(ctx, slog.LevelError, "setup help unavailable", cause, user.LeafLabUserID,
					"grpc_code", code.String())
				return Availability{State: AvailabilityUnavailable, Reason: cause}, nil
			}
		}
	}
	return Availability{State: AvailabilityOn, Reason: ""}, nil
}

type conversationRow struct {
	sessionID string
	nextTurn  int32
	replaced  bool
}

func (s *Service) loadConversationRow(ctx context.Context, userID int64) (*conversationRow, error) {
	var row conversationRow
	err := s.pool.QueryRow(ctx, `
		SELECT whagent_session_id, next_turn, session_replaced
		FROM setup_help_conversation
		WHERE leaflab_user_id = $1`, userID).Scan(&row.sessionID, &row.nextTurn, &row.replaced)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ensureActiveSession returns the user's usable whagent session, replacing a
// finished, idle-expired or missing one with a fresh session. A non-empty
// cause reports a whagent failure; err reports a local database failure.
func (s *Service) ensureActiveSession(ctx context.Context, user User) (*conversationRow, string, error) {
	row, err := s.loadConversationRow(ctx, user.LeafLabUserID)
	if err != nil {
		s.logCause(ctx, slog.LevelError, "setup help conversation load failed", causeDatabaseError, user.LeafLabUserID)
		return nil, causeDatabaseError, err
	}
	if row == nil {
		return s.replaceConversationSession(ctx, user, false)
	}

	sess, err := s.client.GetSession(ctx, row.sessionID)
	if err != nil {
		code, cause := classifyWhagentError(err)
		if code == codes.NotFound {
			return s.replaceConversationSession(ctx, user, true)
		}
		s.logCause(ctx, slog.LevelError, "setup help conversation failed", cause, user.LeafLabUserID,
			"grpc_code", code.String())
		return nil, cause, nil
	}
	if isTerminalState(sess.GetState()) {
		if cause := s.terminalSessionCause(ctx, sess, user.LeafLabUserID); cause != "" {
			s.logTurnFailureOnce(ctx, sess.GetSessionId(), cause, user.LeafLabUserID)
		}
		return s.replaceConversationSession(ctx, user, true)
	}
	return row, "", nil
}

// replaceConversationSession starts a new whagent session for user and stores
// it as the user's conversation, resetting the next turn number to 1.
func (s *Service) replaceConversationSession(ctx context.Context, user User, hadSession bool) (*conversationRow, string, error) {
	sessionID, err := s.client.StartSession(ctx, s.cfg.AgentID, user)
	if err != nil {
		if errors.Is(err, ErrMissingIdentity) {
			s.logCause(ctx, slog.LevelWarn, "setup help start refused", causeMissingIdentity, user.LeafLabUserID)
			return nil, causeMissingIdentity, nil
		}
		code, cause := classifyWhagentError(err)
		s.logCause(ctx, slog.LevelError, "setup help start failed", cause, user.LeafLabUserID,
			"grpc_code", code.String())
		return nil, cause, nil
	}

	if hadSession {
		_, err = s.pool.Exec(ctx, `
			UPDATE setup_help_conversation
			SET whagent_session_id = $2, next_turn = 1,
			    session_started_at = NOW(), updated_at = NOW(),
			    session_replaced = TRUE
			WHERE leaflab_user_id = $1`, user.LeafLabUserID, sessionID)
	} else {
		_, err = s.pool.Exec(ctx, `
			INSERT INTO setup_help_conversation (leaflab_user_id, whagent_session_id, next_turn)
			VALUES ($1, $2, 1)`, user.LeafLabUserID, sessionID)
	}
	if err != nil {
		s.logCause(ctx, slog.LevelError, "setup help conversation save failed", causeDatabaseError, user.LeafLabUserID)
		return nil, causeDatabaseError, err
	}
	return &conversationRow{sessionID: sessionID, nextTurn: 1, replaced: hadSession}, "", nil
}

func (s *Service) readConversation(ctx context.Context, user User, row *conversationRow, sess *whagentpb.Session) (Conversation, error) {
	var events []*whagentpb.TranscriptEvent
	fromSeq := int64(0)
	for {
		resp, err := s.client.ReadTranscript(ctx, row.sessionID, fromSeq)
		if err != nil {
			code, cause := classifyWhagentError(err)
			s.logCause(ctx, slog.LevelError, "setup help transcript read failed", cause, user.LeafLabUserID,
				"grpc_code", code.String())
			return Conversation{}, fmt.Errorf("setup help conversation: %s", cause)
		}
		events = append(events, resp.GetEvents()...)
		if len(resp.GetEvents()) == 0 || resp.GetNextFromSeq() <= fromSeq {
			break
		}
		fromSeq = resp.GetNextFromSeq()
	}

	convo := Conversation{Messages: transcriptMessages(events)}
	state := sess.GetState()

	switch {
	case state == whagentpb.SessionState_SESSION_STATE_RUNNING:
		convo.TurnState = TurnStatePending
	case state == whagentpb.SessionState_SESSION_STATE_FAILED:
		convo.TurnState = TurnStateFailed
		s.logTurnFailureOnce(ctx, sess.GetSessionId(), causeTurnFailed, user.LeafLabUserID)
	case state == whagentpb.SessionState_SESSION_STATE_CAPPED:
		convo.TurnState = TurnStateFailed
		s.logTurnFailureOnce(ctx, sess.GetSessionId(), causeCapped, user.LeafLabUserID)
	case lastTurnFailed(events):
		convo.TurnState = TurnStateFailed
		s.logTurnFailureOnce(ctx, sess.GetSessionId(), causeTurnFailed, user.LeafLabUserID)
	case len(convo.Messages) > 0 && convo.Messages[len(convo.Messages)-1].Role == "user":
		convo.TurnState = TurnStateFailed
		s.logTurnFailureOnce(ctx, sess.GetSessionId(), causeTurnFailed, user.LeafLabUserID)
	default:
		convo.TurnState = TurnStateComplete
	}
	return convo, nil
}

type messagePayload struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func transcriptMessages(events []*whagentpb.TranscriptEvent) []Message {
	messages := make([]Message, 0, len(events)/2+1)
	for _, ev := range events {
		switch ev.GetType() {
		case "user_message", "assistant_message":
			var payload messagePayload
			if err := json.Unmarshal(ev.GetPayload(), &payload); err != nil {
				continue
			}
			role := payload.Role
			if role == "" {
				if ev.GetType() == "user_message" {
					role = "user"
				} else {
					role = "assistant"
				}
			}
			if strings.HasPrefix(ev.GetType(), "assistant_message") && payload.Content == "" {
				continue
			}
			messages = append(messages, Message{
				Turn: ev.GetTurn(),
				Role: role,
				Text: payload.Content,
			})
		}
	}
	return messages
}

// lastTurnFailed reports whether the newest turn ended in a failure event or
// an exhausted response outcome rather than an assistant reply.
func lastTurnFailed(events []*whagentpb.TranscriptEvent) bool {
	if len(events) == 0 {
		return false
	}
	lastTurn := events[len(events)-1].GetTurn()
	hasAssistant := false
	failed := false
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.GetTurn() != lastTurn {
			break
		}
		switch {
		case ev.GetType() == "assistant_message":
			hasAssistant = true
		case ev.GetType() == "failure", ev.GetType() == "capped":
			failed = true
		case ev.GetType() == "response_outcome" && ev.GetResponseOutcome() != nil && ev.GetResponseOutcome().GetFailure() != nil:
			failed = true
		}
	}
	return failed && !hasAssistant
}

func isTerminalState(state whagentpb.SessionState) bool {
	switch state {
	case whagentpb.SessionState_SESSION_STATE_DONE,
		whagentpb.SessionState_SESSION_STATE_STOPPED,
		whagentpb.SessionState_SESSION_STATE_FAILED,
		whagentpb.SessionState_SESSION_STATE_CAPPED,
		whagentpb.SessionState_SESSION_STATE_EXPIRED:
		return true
	default:
		return false
	}
}

// terminalSessionCause names why a terminal session ended, for the operator
// signal on a failed or capped turn; empty for clean endings.
func (s *Service) terminalSessionCause(ctx context.Context, sess *whagentpb.Session, userID int64) string {
	switch sess.GetState() {
	case whagentpb.SessionState_SESSION_STATE_FAILED:
		return causeTurnFailed
	case whagentpb.SessionState_SESSION_STATE_CAPPED:
		return causeCapped
	default:
		return ""
	}
}

// logTurnFailureOnce emits the failed-turn operator signal once per session,
// so conversation polling does not flood the log.
func (s *Service) logTurnFailureOnce(ctx context.Context, sessionID, cause string, userID int64) {
	s.failureMu.Lock()
	if s.failureLogged == nil {
		s.failureLogged = make(map[string]struct{})
	}
	key := sessionID + "|" + cause
	if _, seen := s.failureLogged[key]; seen {
		s.failureMu.Unlock()
		return
	}
	s.failureLogged[key] = struct{}{}
	s.failureMu.Unlock()
	s.logCause(ctx, slog.LevelError, "setup help turn failed", cause, userID)
}

func (s *Service) userIdentityCause(user User) string {
	if user.LeafLabUserID == 0 || strings.TrimSpace(user.OIDCIssuer) == "" || strings.TrimSpace(user.OIDCSub) == "" {
		return causeMissingIdentity
	}
	return ""
}

func (s *Service) misconfigured() bool {
	if s.client == nil || s.client.rpc == nil {
		return true
	}
	if s.cfg.AgentID == "" || s.cfg.WhagentAddress == "" {
		return true
	}
	return false
}

func (s *Service) dailyUsage(ctx context.Context) (int, error) {
	var messages int
	err := s.pool.QueryRow(ctx, `
		SELECT messages FROM setup_help_daily_usage
		WHERE usage_date = (NOW() AT TIME ZONE 'UTC')::date`).Scan(&messages)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return messages, nil
}

// reserveDailySlot atomically takes one message from the shared daily limit
// and reports whether a slot was available.
func (s *Service) reserveDailySlot(ctx context.Context) (bool, error) {
	var messages int
	err := s.pool.QueryRow(ctx, `
		INSERT INTO setup_help_daily_usage (usage_date, messages, updated_at)
		VALUES ((NOW() AT TIME ZONE 'UTC')::date, 1, NOW())
		ON CONFLICT (usage_date) DO UPDATE
		SET messages = setup_help_daily_usage.messages + 1,
		    updated_at = NOW()
		WHERE setup_help_daily_usage.messages < $1
		RETURNING messages`, s.cfg.DailyMessageLimit).Scan(&messages)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// releaseDailySlot gives back a reserved slot when the turn was never
// accepted by whagent-net.
func (s *Service) releaseDailySlot(ctx context.Context) {
	if _, err := s.pool.Exec(ctx, `
		UPDATE setup_help_daily_usage
		SET messages = messages - 1, updated_at = NOW()
		WHERE usage_date = (NOW() AT TIME ZONE 'UTC')::date AND messages > 0`); err != nil {
		s.logCause(ctx, slog.LevelError, "setup help usage release failed", causeDatabaseError, 0)
	}
}

func (s *Service) nextUTCMidnight() time.Time {
	now := s.now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
}

func (s *Service) markSessionReplaced(ctx context.Context, userID int64) {
	if _, err := s.pool.Exec(ctx, `
		UPDATE setup_help_conversation
		SET session_replaced = TRUE, updated_at = NOW()
		WHERE leaflab_user_id = $1`, userID); err != nil {
		s.logCause(ctx, slog.LevelError, "setup help conversation update failed", causeDatabaseError, userID)
	}
}

func (s *Service) clearSessionReplaced(ctx context.Context, userID int64) {
	if _, err := s.pool.Exec(ctx, `
		UPDATE setup_help_conversation
		SET session_replaced = FALSE
		WHERE leaflab_user_id = $1 AND session_replaced`, userID); err != nil {
		s.logCause(ctx, slog.LevelError, "setup help conversation update failed", causeDatabaseError, userID)
	}
}

// logCause writes the operator-visible signal naming a cause, never carrying
// message text, tool arguments or secrets.
func (s *Service) logCause(ctx context.Context, level slog.Level, msg, cause string, userID int64, extra ...any) {
	attrs := []any{"cause", cause, "dependency", "whagent-net"}
	if userID != 0 {
		attrs = append(attrs, "leaflab_user_id", userID)
	}
	attrs = append(attrs, extra...)
	s.log.Log(ctx, level, msg, attrs...)
}

func isUnavailableCode(code codes.Code) bool {
	switch code {
	case codes.Unavailable, codes.DeadlineExceeded, codes.Unauthenticated, codes.PermissionDenied, codes.Canceled:
		return true
	default:
		return false
	}
}

// classifyWhagentError maps a whagent-net call error to a cause label for
// logs and results without retaining the error's own message.
func classifyWhagentError(err error) (codes.Code, string) {
	if err == nil {
		return codes.OK, ""
	}
	if errors.Is(err, ErrMissingIdentity) {
		return codes.InvalidArgument, causeMissingIdentity
	}
	if errors.Is(err, ErrNotConfigured) {
		return codes.FailedPrecondition, causeMisconfigured
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return codes.DeadlineExceeded, causeUnreachable
	}
	if errors.Is(err, context.Canceled) {
		return codes.Canceled, causeCanceled
	}

	code, msg := grpcCodeAndMessage(err)
	switch code {
	case codes.Unavailable, codes.DeadlineExceeded:
		return code, causeUnreachable
	case codes.Canceled:
		return code, causeCanceled
	case codes.Unauthenticated:
		return code, causeAuthFailed
	case codes.PermissionDenied:
		lower := strings.ToLower(msg)
		switch {
		case strings.Contains(lower, "role"):
			return code, causeMissingRole
		case strings.Contains(lower, "allowlist"), strings.Contains(lower, "allowed_client"),
			strings.Contains(lower, "on_behalf_of"), strings.Contains(lower, "on behalf of"):
			return code, causeNotAllowlisted
		default:
			return code, causePermissionDenied
		}
	case codes.NotFound:
		return code, causeSessionNotFound
	case codes.InvalidArgument:
		return code, causeInvalidRequest
	case codes.FailedPrecondition:
		return code, causeFailedPrecondition
	case codes.ResourceExhausted:
		return code, causeQuotaExhausted
	case codes.Unknown:
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "connection refused") || strings.Contains(lower, "no such host") ||
			strings.Contains(lower, "dial tcp") || strings.Contains(lower, "transport") ||
			strings.Contains(lower, "connection error") || strings.Contains(lower, "connect") {
			return code, causeUnreachable
		}
		return code, causeWhagentError
	default:
		return code, causeWhagentError
	}
}

type grpcStatusCarrier interface {
	GRPCStatus() *status.Status
}

func grpcCodeAndMessage(err error) (codes.Code, string) {
	var carrier grpcStatusCarrier
	if errors.As(err, &carrier) {
		st := carrier.GRPCStatus()
		if st != nil {
			return st.Code(), st.Message()
		}
	}
	st := status.Convert(err)
	return st.Code(), st.Message()
}
