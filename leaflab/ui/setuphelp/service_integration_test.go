//go:build integration

package setuphelp

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const setupHelpTimescaleImage = "timescale/timescaledb:latest-pg16"

func newSetupHelpTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: setupHelpTimescaleImage})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	if err != nil {
		t.Fatalf("open database/sql: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	if err := runner.Up(); err != nil {
		t.Fatalf("apply leaflab migrations: %v", err)
	}
	return db.Pool
}

func insertSetupHelpUser(t *testing.T, pool *pgxpool.Pool, sub string, admin bool) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO leaflab_user (oidc_sub) VALUES ($1) RETURNING leaflab_user_id`, sub).Scan(&id); err != nil {
		t.Fatalf("insert leaflab_user %s: %v", sub, err)
	}
	if admin {
		if _, err := pool.Exec(context.Background(),
			`INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, 'admin')`, id); err != nil {
			t.Fatalf("grant admin role: %v", err)
		}
	}
	return id
}

func setupHelpUserFor(id int64, sub string) User {
	return User{
		LeafLabUserID: id,
		OIDCIssuer:    "https://keycloak.example/realms/leaflab",
		OIDCSub:       sub,
	}
}

func newIntegrationSetupHelpService(t *testing.T, pool *pgxpool.Pool, fake *fakeWhagent, limit int, logs *bytes.Buffer) *Service {
	t.Helper()
	cfg := testSetupHelpConfig(true)
	cfg.DailyMessageLimit = limit
	svc := NewService(cfg, pool, &WhagentClient{rpc: fake}, nil)
	svc.now = func() time.Time { return time.Date(2027, 1, 1, 10, 30, 0, 0, time.UTC) }
	if logs != nil {
		svc.log = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return svc
}

func TestSetupHelpTwoUsersNeverShareAConversation(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	fake := newFakeWhagent()
	svc := newIntegrationSetupHelpService(t, pool, fake, 100, nil)
	ctx := context.Background()

	aliceID := insertSetupHelpUser(t, pool, "sub-alice", false)
	bobAdminID := insertSetupHelpUser(t, pool, "sub-bob-admin", true)
	alice := setupHelpUserFor(aliceID, "sub-alice")
	bobAdmin := setupHelpUserFor(bobAdminID, "sub-bob-admin")

	if res, err := svc.Send(ctx, alice, "alice message"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("alice Send = (%+v, %v), want accepted", res, err)
	}
	if res, err := svc.Send(ctx, bobAdmin, "bob message"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("bob Send = (%+v, %v), want accepted", res, err)
	}

	starts := fake.startsFor()
	if len(starts) != 2 {
		t.Fatalf("StartSession calls = %d, want 2", len(starts))
	}
	subjects := map[string]bool{}
	for _, req := range starts {
		subjects[req.GetOnBehalfOf().GetSub()] = true
	}
	if !subjects["sub-alice"] || !subjects["sub-bob-admin"] {
		t.Fatalf("StartSession subjects = %v, want alice and bob admin", subjects)
	}

	aliceConvo, err := svc.Conversation(ctx, alice)
	if err != nil {
		t.Fatalf("alice Conversation: %v", err)
	}
	bobConvo, err := svc.Conversation(ctx, bobAdmin)
	if err != nil {
		t.Fatalf("bob Conversation: %v", err)
	}
	if len(aliceConvo.Messages) != 2 || aliceConvo.Messages[0].Text != "alice message" {
		t.Fatalf("alice messages = %+v, want only alice's", aliceConvo.Messages)
	}
	if len(bobConvo.Messages) != 2 || bobConvo.Messages[0].Text != "bob message" {
		t.Fatalf("bob messages = %+v, want only bob's", bobConvo.Messages)
	}

	var aliceSession, bobSession string
	if err := pool.QueryRow(ctx, `SELECT whagent_session_id FROM setup_help_conversation WHERE leaflab_user_id = $1`, aliceID).Scan(&aliceSession); err != nil {
		t.Fatalf("read alice session: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT whagent_session_id FROM setup_help_conversation WHERE leaflab_user_id = $1`, bobAdminID).Scan(&bobSession); err != nil {
		t.Fatalf("read bob session: %v", err)
	}
	if aliceSession == bobSession {
		t.Fatalf("alice and bob share session %q", aliceSession)
	}

	// Each user only ever sends to the session looked up for their own id;
	// the admin role grants no access to alice's conversation.
	for i, input := range fake.inputs() {
		want := "alice message"
		wantSession := aliceSession
		if i == 1 {
			want = "bob message"
			wantSession = bobSession
		}
		if input != want {
			t.Fatalf("SendTurn[%d] input = %q, want %q", i, input, want)
		}
		if wantSession == "" {
			t.Fatalf("session for send %d empty", i)
		}
	}
}

func TestSetupHelpDailyLimitConcurrentAtomicAndRetryAt(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	fake := newFakeWhagent()
	const limit = 3
	svc := newIntegrationSetupHelpService(t, pool, fake, limit, nil)
	ctx := context.Background()

	const senders = 16
	ids := make([]int64, senders)
	for i := 0; i < senders; i++ {
		ids[i] = insertSetupHelpUser(t, pool, "sub-limit-"+string(rune('a'+i)), false)
	}

	var wg sync.WaitGroup
	results := make([]SendResult, senders)
	errs := make([]error, senders)
	for i := 0; i < senders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			user := setupHelpUserFor(ids[i], "sub-limit-"+string(rune('a'+i)))
			results[i], errs[i] = svc.Send(ctx, user, "message from sender")
		}(i)
	}
	wg.Wait()

	accepted, overLimit := 0, 0
	wantRetry := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	for i := 0; i < senders; i++ {
		if errs[i] != nil {
			t.Fatalf("Send[%d] err = %v", i, errs[i])
		}
		switch results[i].Outcome {
		case SendAccepted:
			accepted++
		case SendOverLimit:
			overLimit++
			if !results[i].RetryAt.Equal(wantRetry) {
				t.Fatalf("Send[%d] RetryAt = %v, want %v", i, results[i].RetryAt, wantRetry)
			}
		default:
			t.Fatalf("Send[%d] outcome = %q, want accepted or over-limit", i, results[i].Outcome)
		}
	}
	if accepted != limit || overLimit != senders-limit {
		t.Fatalf("accepted=%d overLimit=%d, want %d/%d", accepted, overLimit, limit, senders-limit)
	}

	var messages int
	if err := pool.QueryRow(ctx, `SELECT messages FROM setup_help_daily_usage`).Scan(&messages); err != nil {
		t.Fatalf("read daily usage: %v", err)
	}
	if messages != limit {
		t.Fatalf("daily usage = %d, want %d", messages, limit)
	}

	first := setupHelpUserFor(ids[0], "sub-limit-a")
	avail, err := svc.Availability(ctx, first)
	if err != nil {
		t.Fatalf("Availability: %v", err)
	}
	if avail.State != AvailabilityOverLimit || !avail.RetryAt.Equal(wantRetry) {
		t.Fatalf("Availability = %+v, want over-limit retry %v", avail, wantRetry)
	}
}

func TestSetupHelpConversationPersistsAcrossServiceInstances(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	fake := newFakeWhagent()
	fake.setTranscriptPageSize(1)
	ctx := context.Background()

	userID := insertSetupHelpUser(t, pool, "sub-persist", false)
	user := setupHelpUserFor(userID, "sub-persist")

	first := newIntegrationSetupHelpService(t, pool, fake, 100, nil)
	if res, err := first.Send(ctx, user, "first message"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("first Send = (%+v, %v)", res, err)
	}
	if res, err := first.Send(ctx, user, "follow-up message"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("second Send = (%+v, %v)", res, err)
	}

	// A new Service stands in for leaving and returning, or a new UI pod;
	// everything comes back from Postgres and whagent-net.
	second := newIntegrationSetupHelpService(t, pool, fake, 100, nil)
	convo, err := second.Conversation(ctx, user)
	if err != nil {
		t.Fatalf("Conversation: %v", err)
	}
	if convo.TurnState != TurnStateComplete {
		t.Fatalf("TurnState = %q, want complete", convo.TurnState)
	}
	if len(convo.Messages) != 4 {
		t.Fatalf("messages = %d, want 4: %+v", len(convo.Messages), convo.Messages)
	}
	if convo.Messages[0].Text != "first message" || convo.Messages[2].Text != "follow-up message" {
		t.Fatalf("unexpected transcript: %+v", convo.Messages)
	}

	var sessionID string
	var nextTurn int32
	if err := pool.QueryRow(ctx,
		`SELECT whagent_session_id, next_turn FROM setup_help_conversation WHERE leaflab_user_id = $1`, userID).
		Scan(&sessionID, &nextTurn); err != nil {
		t.Fatalf("read conversation row: %v", err)
	}
	if sessionID == "" {
		t.Fatalf("stored session id empty")
	}
	if nextTurn != 3 {
		t.Fatalf("next_turn = %d, want 3", nextTurn)
	}
	if strings.Contains(sessionID, "message") {
		t.Fatalf("session id looks like message text: %q", sessionID)
	}
}

func TestSetupHelpFinishedOrExpiredSessionReplacedCleanly(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state whagentpb.SessionState
	}{
		{"finished", whagentpb.SessionState_SESSION_STATE_DONE},
		{"idle-expired", whagentpb.SessionState_SESSION_STATE_EXPIRED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := newSetupHelpTestPool(t)
			fake := newFakeWhagent()
			svc := newIntegrationSetupHelpService(t, pool, fake, 100, nil)
			ctx := context.Background()

			userID := insertSetupHelpUser(t, pool, "sub-replace-"+tc.name, false)
			user := setupHelpUserFor(userID, "sub-replace-"+tc.name)
			if res, err := svc.Send(ctx, user, "hello"); err != nil || res.Outcome != SendAccepted {
				t.Fatalf("initial Send = (%+v, %v)", res, err)
			}
			firstSession := fake.sessionIDs()[0]
			fake.setSessionState(firstSession, tc.state)

			if res, err := svc.Send(ctx, user, "after finish"); err != nil || res.Outcome != SendAccepted {
				t.Fatalf("Send after terminal = (%+v, %v)", res, err)
			}
			if calls := fake.callNames(); len(calls) == 0 {
				t.Fatalf("no whagent calls recorded")
			}
			if len(fake.sessionIDs()) != 2 {
				t.Fatalf("sessions = %d, want a replacement session", len(fake.sessionIDs()))
			}
			if fake.inputs()[len(fake.inputs())-1] != "after finish" {
				t.Fatalf("last input = %q, want after finish", fake.inputs()[len(fake.inputs())-1])
			}

			convo, err := svc.Conversation(ctx, user)
			if err != nil {
				t.Fatalf("Conversation after replacement: %v", err)
			}
			if !convo.SessionReplaced {
				t.Fatalf("SessionReplaced = false, want true so the user is told")
			}
			if len(convo.Messages) != 2 || convo.Messages[0].Text != "after finish" {
				t.Fatalf("messages on replaced session = %+v, want only the new turn", convo.Messages)
			}

			// Replaced is stated once, then cleared on the next poll.
			again, err := svc.Conversation(ctx, user)
			if err != nil {
				t.Fatalf("second Conversation: %v", err)
			}
			if again.SessionReplaced {
				t.Fatalf("SessionReplaced stayed true on later poll")
			}
		})
	}
}

func TestSetupHelpMissingSessionReplacedOnConversationAndSend(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	fake := newFakeWhagent()
	svc := newIntegrationSetupHelpService(t, pool, fake, 100, nil)
	ctx := context.Background()

	userID := insertSetupHelpUser(t, pool, "sub-missing", false)
	user := setupHelpUserFor(userID, "sub-missing")
	if res, err := svc.Send(ctx, user, "hello"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("initial Send = (%+v, %v)", res, err)
	}
	firstSession := fake.sessionIDs()[0]
	fake.deleteSession(firstSession)

	convo, err := svc.Conversation(ctx, user)
	if err != nil {
		t.Fatalf("Conversation with missing session: %v", err)
	}
	if !convo.SessionReplaced {
		t.Fatalf("Conversation SessionReplaced = false, want true")
	}

	if res, err := svc.Send(ctx, user, "new start"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("Send after missing session = (%+v, %v)", res, err)
	}
	var newSession string
	if err := pool.QueryRow(ctx,
		`SELECT whagent_session_id FROM setup_help_conversation WHERE leaflab_user_id = $1`, userID).
		Scan(&newSession); err != nil {
		t.Fatalf("read conversation row: %v", err)
	}
	if newSession == firstSession || newSession == "" {
		t.Fatalf("session id = %q, want a fresh session replacing %q", newSession, firstSession)
	}
}

func TestSetupHelpSendTurnNotFoundReplacesOnceAndRetries(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	fake := newFakeWhagent()
	svc := newIntegrationSetupHelpService(t, pool, fake, 100, nil)
	ctx := context.Background()

	userID := insertSetupHelpUser(t, pool, "sub-race", false)
	user := setupHelpUserFor(userID, "sub-race")
	if res, err := svc.Send(ctx, user, "hello"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("initial Send = (%+v, %v)", res, err)
	}

	fake.setNotFoundOnce()
	res, err := svc.Send(ctx, user, "retry me")
	if err != nil {
		t.Fatalf("Send after NotFound: %v", err)
	}
	if res.Outcome != SendAccepted {
		t.Fatalf("Send outcome = %q, want accepted", res.Outcome)
	}
	if len(fake.sessionIDs()) != 2 {
		t.Fatalf("sessions = %d, want one clean replacement", len(fake.sessionIDs()))
	}
	if got := fake.inputs(); len(got) != 3 || got[1] != "retry me" || got[2] != "retry me" {
		t.Fatalf("inputs = %v, want retry once on replacement", got)
	}
}

func TestSetupHelpDistinctFailureOutcomesAndLogSignals(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	ctx := context.Background()

	t.Run("failed turn releases slot and logs cause only", func(t *testing.T) {
		fake := newFakeWhagent()
		fake.setSendTurnErr(status.Error(codes.Internal, "model backend exploded"))
		var logs bytes.Buffer
		svc := newIntegrationSetupHelpService(t, pool, fake, 100, &logs)
		userID := insertSetupHelpUser(t, pool, "sub-turn-fail", false)
		user := setupHelpUserFor(userID, "sub-turn-fail")

		const secretText = "secret turn content 12345"
		res, err := svc.Send(ctx, user, secretText)
		if err != nil {
			t.Fatalf("Send err = %v", err)
		}
		if res.Outcome != SendTurnFailed {
			t.Fatalf("Send outcome = %q, want turn-failed", res.Outcome)
		}
		var messages int
		if err := pool.QueryRow(ctx, `SELECT COALESCE(SUM(messages), 0) FROM setup_help_daily_usage`).Scan(&messages); err != nil {
			t.Fatalf("read usage: %v", err)
		}
		if messages != 0 {
			t.Fatalf("daily usage = %d, want failed turn slot released", messages)
		}
		out := logs.String()
		if !strings.Contains(out, causeWhagentError) {
			t.Fatalf("logs missing cause %s: %s", causeWhagentError, out)
		}
		if strings.Contains(out, secretText) || strings.Contains(out, "model backend exploded") {
			t.Fatalf("logs leaked turn text or upstream error: %s", out)
		}
	})

	t.Run("unreachable is distinct from failed turn", func(t *testing.T) {
		fake := newFakeWhagent()
		unreachable := status.Error(codes.Unavailable, "dial tcp: connection refused")
		fake.setSendTurnErr(unreachable)
		fake.setGetSessionErr(unreachable)
		var logs bytes.Buffer
		svc := newIntegrationSetupHelpService(t, pool, fake, 100, &logs)
		userID := insertSetupHelpUser(t, pool, "sub-unreachable", false)
		user := setupHelpUserFor(userID, "sub-unreachable")

		res, err := svc.Send(ctx, user, "hello?")
		if err != nil {
			t.Fatalf("Send err = %v", err)
		}
		if res.Outcome != SendUnavailable || res.Reason != causeUnreachable {
			t.Fatalf("Send = %+v, want unavailable/%s", res, causeUnreachable)
		}
		avail, err := svc.Availability(ctx, user)
		if err != nil {
			t.Fatalf("Availability err = %v", err)
		}
		if avail.State != AvailabilityUnavailable || avail.Reason != causeUnreachable {
			t.Fatalf("Availability = %+v, want unavailable/%s", avail, causeUnreachable)
		}
		if !strings.Contains(logs.String(), causeUnreachable) {
			t.Fatalf("logs missing cause %s: %s", causeUnreachable, logs.String())
		}
	})

	t.Run("missing role and not allowlisted are named", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			msg   string
			cause string
		}{
			{"missing role", "caller lacks required role whagent-leaflab-setup-help", causeMissingRole},
			{"not allowlisted", "client not in WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS allowlist", causeNotAllowlisted},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWhagent()
				fake.setStartErr(status.Error(codes.PermissionDenied, tc.msg))
				var logs bytes.Buffer
				svc := newIntegrationSetupHelpService(t, pool, fake, 100, &logs)
				userID := insertSetupHelpUser(t, pool, "sub-"+tc.name, false)
				user := setupHelpUserFor(userID, "sub-"+tc.name)

				res, err := svc.Send(ctx, user, "private message")
				if err != nil {
					t.Fatalf("Send err = %v", err)
				}
				if res.Outcome != SendUnavailable || res.Reason != tc.cause {
					t.Fatalf("Send = %+v, want unavailable/%s", res, tc.cause)
				}
				out := logs.String()
				if !strings.Contains(out, tc.cause) {
					t.Fatalf("logs missing cause %s: %s", tc.cause, out)
				}
				if strings.Contains(out, "private message") || strings.Contains(out, testSetupHelpConfig(true).ClientSecret) {
					t.Fatalf("logs leaked message text or secret: %s", out)
				}
			})
		}
	})
}

func TestSetupHelpFailedTurnTranscriptIsStateFailedAndLoggedOnce(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	fake := newFakeWhagent()
	var logs bytes.Buffer
	svc := newIntegrationSetupHelpService(t, pool, fake, 100, &logs)
	ctx := context.Background()

	userID := insertSetupHelpUser(t, pool, "sub-failed-turn", false)
	user := setupHelpUserFor(userID, "sub-failed-turn")
	if res, err := svc.Send(ctx, user, "hello"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("initial Send = (%+v, %v)", res, err)
	}
	sessionID := fake.sessionIDs()[0]
	fake.appendEvent(sessionID, &whagentpb.TranscriptEvent{
		Turn:    2,
		Type:    "user_message",
		Payload: []byte(`{"role":"user","content":"another question"}`),
	})
	fake.appendEvent(sessionID, &whagentpb.TranscriptEvent{
		Turn: 2,
		Type: "failure",
	})
	fake.setSessionState(sessionID, whagentpb.SessionState_SESSION_STATE_FAILED)

	convo, err := svc.Conversation(ctx, user)
	if err != nil {
		t.Fatalf("Conversation: %v", err)
	}
	if convo.TurnState != TurnStateFailed {
		t.Fatalf("TurnState = %q, want failed", convo.TurnState)
	}
	first := strings.Count(logs.String(), causeTurnFailed)
	if first != 1 {
		t.Fatalf("failed-turn log count = %d, want 1: %s", first, logs.String())
	}
	if strings.Contains(logs.String(), "another question") {
		t.Fatalf("log leaked message text: %s", logs.String())
	}
	// Polling again does not flood the log with duplicate failure signals.
	if _, err := svc.Conversation(ctx, user); err != nil {
		t.Fatalf("second Conversation: %v", err)
	}
	if got := strings.Count(logs.String(), causeTurnFailed); got != 1 {
		t.Fatalf("failed-turn log count after poll = %d, want 1", got)
	}
}

func TestSetupHelpConversationPendingWhileRunning(t *testing.T) {
	pool := newSetupHelpTestPool(t)
	fake := newFakeWhagent()
	svc := newIntegrationSetupHelpService(t, pool, fake, 100, nil)
	ctx := context.Background()

	userID := insertSetupHelpUser(t, pool, "sub-running", false)
	user := setupHelpUserFor(userID, "sub-running")
	if res, err := svc.Send(ctx, user, "hello"); err != nil || res.Outcome != SendAccepted {
		t.Fatalf("initial Send = (%+v, %v)", res, err)
	}
	sessionID := fake.sessionIDs()[0]
	fake.setSessionState(sessionID, whagentpb.SessionState_SESSION_STATE_RUNNING)

	convo, err := svc.Conversation(ctx, user)
	if err != nil {
		t.Fatalf("Conversation: %v", err)
	}
	if convo.TurnState != TurnStatePending {
		t.Fatalf("TurnState = %q, want pending", convo.TurnState)
	}
}
