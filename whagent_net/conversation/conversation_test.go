package conversation

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// conversationHookSpy is a Hook that answers with reply or err and counts calls.
type conversationHookSpy struct {
	mu       sync.Mutex
	reply    Reservation
	err      error
	reserves int
	releases int
}

func (h *conversationHookSpy) Reserve(_ context.Context, _ User) (Reservation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reserves++
	return h.reply, h.err
}

func (h *conversationHookSpy) Release(_ context.Context, _ User) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.releases++
}

func (h *conversationHookSpy) counts() (reserves, releases int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reserves, h.releases
}

// conversationTestUser is a linked user; its identity is the one sessions start as.
var conversationTestUser = User{ID: "host-user-1", Issuer: "https://issuer.test", Subject: "sub-1"}

// conversationTestRig wires a client to a FakeWhagent, a MemoryStore, an
// allowing hook, and a text log it can read back.
type conversationTestRig struct {
	client *Client
	fake   *FakeWhagent
	store  *MemoryStore
	hook   *conversationHookSpy
	logs   *bytes.Buffer
}

func newConversationTestRig(t *testing.T) *conversationTestRig {
	t.Helper()
	rig := &conversationTestRig{
		fake:  NewFakeWhagent(),
		store: NewMemoryStore(),
		hook:  &conversationHookSpy{reply: Reservation{Allowed: true}},
		logs:  &bytes.Buffer{},
	}
	rig.client = NewClientWithRPC(rig.fake, Config{
		AgentID: "agent-test",
		Store:   rig.store,
		Hook:    rig.hook,
		Logger:  slog.New(slog.NewTextHandler(rig.logs, nil)),
	})
	return rig
}

// sendAccepted sends text as conversationTestUser and fails unless it is accepted.
func (rig *conversationTestRig) sendAccepted(t *testing.T, text string) Result {
	t.Helper()
	res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: text})
	if res.Outcome != OutcomeAccepted {
		t.Fatalf("Send(%q) = %+v, want accepted", text, res)
	}
	return res
}

// storedSessionID returns the session the user's stored record points at.
func (rig *conversationTestRig) storedSessionID(t *testing.T) string {
	t.Helper()
	rec, ok, err := rig.store.Get(context.Background(), conversationTestUser.ID)
	if err != nil || !ok {
		t.Fatalf("stored record: ok=%v err=%v, want a record", ok, err)
	}
	return rec.SessionID
}

// assertNoWhagentCalls fails if any session RPC was made.
func assertNoWhagentCalls(t *testing.T, fake *FakeWhagent) {
	t.Helper()
	for _, method := range []string{"StartSession", "GetSession", "SendTurn"} {
		if n := fake.Calls(method); n != 0 {
			t.Fatalf("%s calls = %d, want 0", method, n)
		}
	}
}

func TestConversationSendFirstMessageStartsPrivateSession(t *testing.T) {
	rig := newConversationTestRig(t)
	res := rig.sendAccepted(t, "hello")
	if res.Turn != 1 || res.Replaced {
		t.Fatalf("Send = %+v, want turn 1 and not replaced", res)
	}

	starts := rig.fake.StartRequests()
	if len(starts) != 1 {
		t.Fatalf("StartSession calls = %d, want 1", len(starts))
	}
	obo := starts[0].GetOnBehalfOf()
	if starts[0].GetAgentId() != "agent-test" || obo.GetIss() != conversationTestUser.Issuer ||
		obo.GetSub() != conversationTestUser.Subject {
		t.Fatalf("StartSession = agent %q on_behalf_of %v, want agent-test as the user", starts[0].GetAgentId(), obo)
	}

	sessionID := rig.storedSessionID(t)
	if started := rig.fake.Sessions(); len(started) != 1 || sessionID != started[0] {
		t.Fatalf("stored session %q, started %v", sessionID, started)
	}
	rec, _, _ := rig.store.Get(context.Background(), conversationTestUser.ID)
	if rec.LatestTurn != 1 {
		t.Fatalf("LatestTurn = %d, want 1", rec.LatestTurn)
	}
	sent := rig.fake.SentTurns(sessionID)
	if len(sent) != 1 || sent[0].GetInput() != "hello" || sent[0].HostContext != nil {
		t.Fatalf("sent turns = %v, want one turn with input hello and no host context", sent)
	}
	if _, releases := rig.hook.counts(); releases != 0 {
		t.Fatalf("releases = %d for an accepted send, want 0", releases)
	}
}

func TestConversationSendSecondMessageReusesSession(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "one")
	res := rig.sendAccepted(t, "two")
	if res.Turn != 2 || res.Replaced {
		t.Fatalf("second Send = %+v, want turn 2 and not replaced", res)
	}
	if n := rig.fake.Calls("StartSession"); n != 1 {
		t.Fatalf("StartSession calls = %d, want 1", n)
	}
}

func TestConversationSendConcurrentFirstMessagesStartOneSession(t *testing.T) {
	rig := newConversationTestRig(t)
	const senders = 8
	results := make([]Result, senders)
	var wg sync.WaitGroup
	for i := range senders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = rig.client.Send(context.Background(), conversationTestUser, Input{Text: "hi"})
		}()
	}
	wg.Wait()

	if n := rig.fake.Calls("StartSession"); n != 1 {
		t.Fatalf("StartSession calls = %d, want exactly 1", n)
	}
	for i, res := range results {
		if res.Outcome != OutcomeAccepted {
			t.Fatalf("sender %d = %+v, want accepted", i, res)
		}
	}
	rec, _, _ := rig.store.Get(context.Background(), conversationTestUser.ID)
	if rec.LatestTurn != senders {
		t.Fatalf("LatestTurn = %d, want %d", rec.LatestTurn, senders)
	}
}

func TestConversationSendHostContextIsOmittedWhenEmpty(t *testing.T) {
	rig := newConversationTestRig(t)
	ctx := context.Background()
	rig.client.Send(ctx, conversationTestUser, Input{Text: "with page", HostContext: "page context"})
	rig.client.Send(ctx, conversationTestUser, Input{Text: "bare"})

	sent := rig.fake.SentTurns(rig.storedSessionID(t))
	if len(sent) != 2 {
		t.Fatalf("sent turns = %d, want 2", len(sent))
	}
	if sent[0].HostContext == nil || *sent[0].HostContext != "page context" {
		t.Fatalf("first turn host context = %v, want page context", sent[0].HostContext)
	}
	if sent[1].HostContext != nil {
		t.Fatalf("second turn host context = %q, want none", *sent[1].HostContext)
	}
}

func TestConversationSendRefusesBeforeReserving(t *testing.T) {
	oversized := strings.Repeat("a", MaxHostContextBytes+1)
	cases := []struct {
		name  string
		user  User
		in    Input
		want  Outcome
		cause Cause
	}{
		{"empty issuer", User{ID: "u", Subject: "s"}, Input{Text: "hi"}, OutcomeMisconfigured, CauseMisconfigured},
		{"empty subject", User{ID: "u", Issuer: "i"}, Input{Text: "hi"}, OutcomeMisconfigured, CauseMisconfigured},
		{"blank subject", User{ID: "u", Issuer: "i", Subject: "  "}, Input{Text: "hi"}, OutcomeMisconfigured, CauseMisconfigured},
		{"no host user id", User{Issuer: "i", Subject: "s"}, Input{Text: "hi"}, OutcomeMisconfigured, CauseMisconfigured},
		{"oversized host context", conversationTestUser, Input{Text: "hi", HostContext: oversized}, OutcomeInvalidInput, CauseInvalidInput},
		{"host context not utf-8", conversationTestUser, Input{Text: "hi", HostContext: "\xff"}, OutcomeInvalidInput, CauseInvalidInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newConversationTestRig(t)
			res := rig.client.Send(context.Background(), tc.user, tc.in)
			if res.Outcome != tc.want || res.Cause != tc.cause {
				t.Fatalf("Send = %+v, want outcome %s cause %s", res, tc.want, tc.cause)
			}
			if reserves, _ := rig.hook.counts(); reserves != 0 {
				t.Fatalf("hook reserves = %d, want 0", reserves)
			}
			assertNoWhagentCalls(t, rig.fake)
		})
	}
}

func TestConversationSendHookRefusalSendsNothing(t *testing.T) {
	rig := newConversationTestRig(t)
	retryAt := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	rig.hook.reply = Reservation{Allowed: false, RetryAt: retryAt}

	res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "hi"})
	if res.Outcome != OutcomeHookRefused || res.Cause != CauseHookRefused || !res.RetryAt.Equal(retryAt) {
		t.Fatalf("Send = %+v, want hook_refused with retry time", res)
	}
	if _, releases := rig.hook.counts(); releases != 0 {
		t.Fatalf("releases = %d for a refused reservation, want 0", releases)
	}
	assertNoWhagentCalls(t, rig.fake)
}

func TestConversationSendHookErrorFailsClosed(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.hook.err = errors.New("hook store down")

	res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "hi"})
	if res.Outcome != OutcomeHookRefused {
		t.Fatalf("Send = %+v, want hook_refused", res)
	}
	if _, releases := rig.hook.counts(); releases != 0 {
		t.Fatalf("releases = %d after a hook error, want 0", releases)
	}
	assertNoWhagentCalls(t, rig.fake)
}

func TestConversationSendNeverUsesNonPrivateSession(t *testing.T) {
	t.Run("new session not private", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.fake.SetPrivateSessions(false)

		res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "hi"})
		if res.Outcome != OutcomeMisconfigured {
			t.Fatalf("Send = %+v, want misconfigured", res)
		}
		if _, ok, _ := rig.store.Get(context.Background(), conversationTestUser.ID); ok {
			t.Fatal("non-private session stored as the user's conversation")
		}
		if n := rig.fake.Calls("SendTurn"); n != 0 {
			t.Fatalf("SendTurn calls = %d, want 0", n)
		}
		if _, releases := rig.hook.counts(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
	})

	t.Run("stored session turned not private", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.sendAccepted(t, "first")
		sessionID := rig.storedSessionID(t)
		rig.fake.SetSessionPrivate(sessionID, false)

		res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "second"})
		if res.Outcome != OutcomeMisconfigured {
			t.Fatalf("Send = %+v, want misconfigured", res)
		}
		if sent := rig.fake.SentTurns(sessionID); len(sent) != 1 {
			t.Fatalf("turns sent on non-private session = %d, want 1", len(sent))
		}
		rec, _, _ := rig.store.Get(context.Background(), conversationTestUser.ID)
		if rec.SessionID != "" {
			t.Fatal("non-private session still stored as the user's conversation")
		}
		if _, releases := rig.hook.counts(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
		// The next send starts a new private session; the old one gets no more turns.
		rig.sendAccepted(t, "third")
		if rig.storedSessionID(t) == sessionID {
			t.Fatal("next send reused the non-private session")
		}
		if n := rig.fake.Calls("StartSession"); n != 2 {
			t.Fatalf("StartSession calls = %d, want 2", n)
		}
		if sent := rig.fake.SentTurns(sessionID); len(sent) != 1 {
			t.Fatalf("turns sent on non-private session = %d, want 1", len(sent))
		}
	})
}

func TestConversationSendReplacesEndedSession(t *testing.T) {
	cases := []struct {
		name string
		end  func(f *FakeWhagent, sessionID string)
	}{
		{"done", func(f *FakeWhagent, id string) { f.EndSession(id, whagentpb.SessionState_SESSION_STATE_DONE) }},
		{"capped by turns", func(f *FakeWhagent, id string) { f.CapSession(id, whagentpb.CapKind_CAP_KIND_TURNS) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newConversationTestRig(t)
			rig.sendAccepted(t, "first")
			oldID := rig.storedSessionID(t)
			tc.end(rig.fake, oldID)

			res := rig.sendAccepted(t, "second")
			if !res.Replaced || res.Turn != 1 {
				t.Fatalf("Send = %+v, want replaced on a fresh turn 1", res)
			}
			if rig.storedSessionID(t) == oldID {
				t.Fatal("record still points at the ended session")
			}
		})
	}
}

func TestConversationSendReplacesMissingSession(t *testing.T) {
	rig := newConversationTestRig(t)
	ctx := context.Background()
	if err := rig.store.Put(ctx, conversationTestUser.ID, Record{
		SessionID: "session-that-was-deleted",
		Issuer:    conversationTestUser.Issuer,
		Subject:   conversationTestUser.Subject,
	}); err != nil {
		t.Fatal(err)
	}

	res := rig.sendAccepted(t, "hi")
	if !res.Replaced {
		t.Fatalf("Send = %+v, want replaced", res)
	}
	if rig.storedSessionID(t) == "session-that-was-deleted" {
		t.Fatal("record still points at the missing session")
	}
}

func TestConversationSendOtherIdentityStartsNewConversation(t *testing.T) {
	rig := newConversationTestRig(t)
	ctx := context.Background()
	if err := rig.store.Put(ctx, conversationTestUser.ID, Record{
		SessionID: "someone-elses-session",
		Issuer:    "https://other.test",
		Subject:   "someone-else",
	}); err != nil {
		t.Fatal(err)
	}

	res := rig.sendAccepted(t, "hi")
	if res.Replaced {
		t.Fatalf("Send = %+v, want not replaced: identity changed, not ended", res)
	}
	if n := rig.fake.Calls("GetSession"); n != 0 {
		t.Fatalf("GetSession calls = %d, want 0: never read another identity's conversation", n)
	}
	rec, _, _ := rig.store.Get(ctx, conversationTestUser.ID)
	if rec.Issuer != conversationTestUser.Issuer || rec.Subject != conversationTestUser.Subject ||
		rec.SessionID == "someone-elses-session" {
		t.Fatalf("record = %+v, want the current user's new conversation", rec)
	}
}

func TestConversationSendSpendCapKeepsSession(t *testing.T) {
	t.Run("capped before the send", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.sendAccepted(t, "first")
		sessionID := rig.storedSessionID(t)
		rig.fake.CapSession(sessionID, whagentpb.CapKind_CAP_KIND_COST)

		res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "second"})
		if res.Outcome != OutcomeRefused || res.Cause != CauseSpendCap {
			t.Fatalf("Send = %+v, want refused with spend_cap", res)
		}
		if rig.storedSessionID(t) != sessionID {
			t.Fatal("spend cap replaced the session; a fresh one would reset the cap")
		}
		if _, releases := rig.hook.counts(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
	})

	t.Run("capped during the send", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.sendAccepted(t, "first")
		sessionID := rig.storedSessionID(t)
		rig.fake.CapOnNextSend(sessionID, whagentpb.CapKind_CAP_KIND_COST)

		res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "second"})
		if res.Outcome != OutcomeRefused || res.Cause != CauseSpendCap {
			t.Fatalf("Send = %+v, want refused with spend_cap", res)
		}
		if rig.storedSessionID(t) != sessionID {
			t.Fatal("spend cap replaced the session")
		}
		if sent := rig.fake.SentTurns(sessionID); len(sent) != 1 {
			t.Fatalf("accepted turns = %d, want 1", len(sent))
		}
	})
}

func TestConversationSendNotAcceptedKeepsSession(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		want  Outcome
		cause Cause
	}{
		{"whagent unavailable", status.Error(codes.Unavailable, "whagent down"), OutcomeUnavailable, CauseUnavailable},
		{"whagent refused", status.Error(codes.PermissionDenied, "not allowed"), OutcomeRefused, CauseRefused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newConversationTestRig(t)
			rig.sendAccepted(t, "first")
			sessionID := rig.storedSessionID(t)
			rig.fake.FailRPC("SendTurn", tc.err)

			res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "second"})
			if res.Outcome != tc.want || res.Cause != tc.cause {
				t.Fatalf("Send = %+v, want outcome %s cause %s", res, tc.want, tc.cause)
			}
			if rig.storedSessionID(t) != sessionID {
				t.Fatal("unaccepted send changed the session")
			}
			if _, releases := rig.hook.counts(); releases != 1 {
				t.Fatalf("releases = %d, want 1", releases)
			}

			rig.fake.FailRPC("SendTurn", nil)
			if next := rig.sendAccepted(t, "third"); next.Turn != 2 {
				t.Fatalf("turn after recovery = %d, want 2: the refused turn was not accepted", next.Turn)
			}
		})
	}
}

func TestConversationSendNotAcceptedLogsRecordWithoutText(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "first")
	sessionID := rig.storedSessionID(t)
	rig.fake.FailRPC("SendTurn", status.Error(codes.PermissionDenied, "secret refusal detail"))

	rig.client.Send(context.Background(), conversationTestUser, Input{
		Text:        "private message text",
		HostContext: "private page context",
	})

	out := rig.logs.String()
	for _, want := range []string{
		"record=send_not_accepted",
		"cause=refused",
		"session_id=" + sessionID,
		"session_state=running",
		"user_sub=" + conversationTestUser.Subject,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q:\n%s", want, out)
		}
	}
	for _, secret := range []string{"private message text", "private page context", "secret refusal detail"} {
		if strings.Contains(out, secret) {
			t.Fatalf("log carries %q:\n%s", secret, out)
		}
	}
}

func TestConversationSendNotAcceptedRecordLevelAndCause(t *testing.T) {
	oversized := strings.Repeat("a", MaxHostContextBytes+1)
	cases := []struct {
		name  string
		prime bool
		setup func(rig *conversationTestRig, sessionID string)
		in    Input
		level string
		cause Cause
	}{
		{"hook refused", false, func(rig *conversationTestRig, _ string) {
			rig.hook.reply = Reservation{Allowed: false}
		}, Input{Text: "hi"}, "INFO", CauseHookRefused},
		{"invalid input", false, nil, Input{Text: "hi", HostContext: oversized}, "INFO", CauseInvalidInput},
		{"spend cap", true, func(rig *conversationTestRig, id string) {
			rig.fake.CapSession(id, whagentpb.CapKind_CAP_KIND_COST)
		}, Input{Text: "hi"}, "INFO", CauseSpendCap},
		{"whagent unavailable", true, func(rig *conversationTestRig, _ string) {
			rig.fake.FailRPC("SendTurn", status.Error(codes.Unavailable, "whagent down"))
		}, Input{Text: "hi"}, "ERROR", CauseUnavailable},
		{"misconfigured", false, func(rig *conversationTestRig, _ string) {
			rig.fake.SetPrivateSessions(false)
		}, Input{Text: "hi"}, "ERROR", CauseMisconfigured},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newConversationTestRig(t)
			sessionID := ""
			if tc.prime {
				rig.sendAccepted(t, "first")
				sessionID = rig.storedSessionID(t)
			}
			if tc.setup != nil {
				tc.setup(rig, sessionID)
			}
			rig.logs.Reset()

			rig.client.Send(context.Background(), conversationTestUser, tc.in)

			var line string
			for _, l := range strings.Split(rig.logs.String(), "\n") {
				if strings.Contains(l, "record=send_not_accepted") {
					line = l
				}
			}
			if line == "" {
				t.Fatalf("no send_not_accepted record:\n%s", rig.logs.String())
			}
			for _, want := range []string{"level=" + tc.level, "cause=" + string(tc.cause)} {
				if !strings.Contains(line, want) {
					t.Fatalf("record %q missing %q", line, want)
				}
			}
		})
	}
}
