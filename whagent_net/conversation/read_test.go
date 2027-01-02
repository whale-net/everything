package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// readTestGetFailStore is a Store whose Get always fails.
type readTestGetFailStore struct{ Store }

func (readTestGetFailStore) Get(context.Context, string) (Record, bool, error) {
	return Record{}, false, errors.New("store down")
}

// readTestMessage is a committed user or assistant message on turn.
func readTestMessage(eventType string, turn int32, text string) *whagentpb.TranscriptEvent {
	role := "user"
	if eventType == events.EventTypeAssistantMessage {
		role = "assistant"
	}
	payload, _ := json.Marshal(map[string]string{"role": role, "content": text})
	return &whagentpb.TranscriptEvent{Type: eventType, Turn: turn, Payload: payload}
}

// readTestHostContext is the host context committed for turn.
func readTestHostContext(turn int32, text string) *whagentpb.TranscriptEvent {
	payload, _ := json.Marshal(events.HostContextEventPayload{Context: text})
	return &whagentpb.TranscriptEvent{Type: events.EventTypeHostContext, Turn: turn, Payload: payload}
}

// readTestEvent is a committed event of eventType on turn, with no payload.
func readTestEvent(eventType string, turn int32) *whagentpb.TranscriptEvent {
	return &whagentpb.TranscriptEvent{Type: eventType, Turn: turn}
}

// readTestFailedOutcome is the response_outcome event for a turn whose reply
// failed its contract.
func readTestFailedOutcome(turn int32) *whagentpb.TranscriptEvent {
	return &whagentpb.TranscriptEvent{
		Type: events.EventTypeResponseOutcome,
		Turn: turn,
		ResponseOutcome: &whagentpb.ResponseOutcome{Outcome: &whagentpb.ResponseOutcome_Failure{
			Failure: &whagentpb.ResponseFailure{Code: "schema_invalid"},
		}},
	}
}

// readTestRead reads the signed-in test user's conversation; it fails the test on error.
func readTestRead(t *testing.T, client *Client) Conversation {
	t.Helper()
	conv, err := client.Read(context.Background(), conversationTestUser)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return conv
}

// readTestExpectTexts fails unless conv's messages are want, as "role: text" in order.
func readTestExpectTexts(t *testing.T, conv Conversation, want ...string) {
	t.Helper()
	got := make([]string, 0, len(conv.Messages))
	for _, m := range conv.Messages {
		got = append(got, m.Role+": "+m.Text)
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("messages = %q, want %q", got, want)
	}
}

// readTestExpectUnavailable fails unless Read reports ErrUnavailable and no conversation.
func readTestExpectUnavailable(t *testing.T, client *Client) {
	t.Helper()
	conv, err := client.Read(context.Background(), conversationTestUser)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Read err = %v, want ErrUnavailable", err)
	}
	if conv.Turn != "" || conv.Replaced || conv.Messages != nil {
		t.Fatalf("Read = %+v, want no conversation", conv)
	}
}

// readTestReadCalls counts the session reads Read makes on the fake.
func readTestReadCalls(fake *FakeWhagent) int {
	return fake.Calls("GetSession") + fake.Calls("ReadTranscript")
}

func TestConversationReadNoConversationReadsNothing(t *testing.T) {
	rig := newConversationTestRig(t)
	conv := readTestRead(t, rig.client)
	if conv.Turn != TurnComplete || conv.Replaced || len(conv.Messages) != 0 {
		t.Fatalf("Read = %+v, want an empty complete conversation", conv)
	}
	if n := readTestReadCalls(rig.fake); n != 0 {
		t.Fatalf("session reads = %d, want 0", n)
	}
}

func TestConversationReadNotLinkedReadsNothing(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	before := readTestReadCalls(rig.fake)
	for _, user := range []User{
		{ID: conversationTestUser.ID, Issuer: "", Subject: conversationTestUser.Subject},
		{ID: conversationTestUser.ID, Issuer: conversationTestUser.Issuer, Subject: " "},
		{ID: "", Issuer: conversationTestUser.Issuer, Subject: conversationTestUser.Subject},
	} {
		if _, err := rig.client.Read(context.Background(), user); !errors.Is(err, ErrNotLinked) {
			t.Fatalf("Read(%+v) err = %v, want ErrNotLinked", user, err)
		}
	}
	if n := readTestReadCalls(rig.fake) - before; n != 0 {
		t.Fatalf("session reads = %d, want 0", n)
	}
}

func TestConversationReadOtherIdentityReadsNothing(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	rig.fake.CommitTranscript(rig.storedSessionID(t), readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	before := readTestReadCalls(rig.fake)
	for _, other := range []User{
		{ID: conversationTestUser.ID, Issuer: conversationTestUser.Issuer, Subject: "sub-2"},
		{ID: conversationTestUser.ID, Issuer: "https://other.test", Subject: conversationTestUser.Subject},
	} {
		conv, err := rig.client.Read(context.Background(), other)
		if err != nil {
			t.Fatalf("Read(%+v): %v", other, err)
		}
		if conv.Turn != TurnComplete || conv.Replaced || len(conv.Messages) != 0 {
			t.Fatalf("Read(%+v) = %+v, want an empty complete conversation", other, conv)
		}
	}
	if n := readTestReadCalls(rig.fake) - before; n != 0 {
		t.Fatalf("session reads = %d, want 0", n)
	}
}

func TestConversationReadPendingBeforeTurnCommits(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	conv := readTestRead(t, rig.client)
	if conv.Turn != TurnPending || len(conv.Messages) != 0 {
		t.Fatalf("Read = %+v, want pending with no messages", conv)
	}
}

func TestConversationReadPendingWhileReplyIsEmpty(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	id := rig.storedSessionID(t)
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeAssistantMessage, 1, ""))
	conv := readTestRead(t, rig.client)
	if conv.Turn != TurnPending {
		t.Fatalf("Turn = %q, want pending: an empty assistant message is no reply", conv.Turn)
	}
	readTestExpectTexts(t, conv, "user: hello")
}

func TestConversationReadCompleteWithReplyHidesHostContext(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	id := rig.storedSessionID(t)
	rig.fake.CommitTranscript(id, readTestHostContext(1, "page: account settings"))
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeAssistantMessage, 1, "hi there"))
	conv := readTestRead(t, rig.client)
	if conv.Turn != TurnComplete {
		t.Fatalf("Turn = %q, want complete", conv.Turn)
	}
	readTestExpectTexts(t, conv, "user: hello", "assistant: hi there")
}

func TestConversationReadFailedWhenCappedWithoutReply(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	id := rig.storedSessionID(t)
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	rig.fake.CommitTranscript(id, readTestEvent(events.EventTypeCapped, 1))
	rig.fake.CapSession(id, whagentpb.CapKind_CAP_KIND_TURNS)
	conv := readTestRead(t, rig.client)
	if conv.Turn != TurnFailed {
		t.Fatalf("Turn = %q, want failed", conv.Turn)
	}
	readTestExpectTexts(t, conv, "user: hello")
}

func TestConversationReadFailedWhenSessionFailedWithoutReply(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	id := rig.storedSessionID(t)
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	rig.fake.CommitTranscript(id, readTestEvent(events.EventTypeFailure, 1))
	rig.fake.EndSession(id, whagentpb.SessionState_SESSION_STATE_FAILED)
	if conv := readTestRead(t, rig.client); conv.Turn != TurnFailed {
		t.Fatalf("Turn = %q, want failed", conv.Turn)
	}
}

func TestConversationReadFailedWhenResponseOutcomeFailsWithoutReply(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	id := rig.storedSessionID(t)
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	rig.fake.CommitTranscript(id, readTestFailedOutcome(1))
	// The session is still running: the failed outcome alone ends the turn.
	if conv := readTestRead(t, rig.client); conv.Turn != TurnFailed {
		t.Fatalf("Turn = %q, want failed", conv.Turn)
	}
}

func TestConversationReadFailedWhenSessionEndedWithoutReply(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	id := rig.storedSessionID(t)
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	rig.fake.EndSession(id, whagentpb.SessionState_SESSION_STATE_DONE)
	if conv := readTestRead(t, rig.client); conv.Turn != TurnFailed {
		t.Fatalf("Turn = %q, want failed: an ended session gives no reply", conv.Turn)
	}
}

func TestConversationReadCompleteWhenSessionEndedAfterReply(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	id := rig.storedSessionID(t)
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeUserMessage, 1, "hello"))
	rig.fake.CommitTranscript(id, readTestMessage(events.EventTypeAssistantMessage, 1, "hi"))
	rig.fake.EndSession(id, whagentpb.SessionState_SESSION_STATE_DONE)
	if conv := readTestRead(t, rig.client); conv.Turn != TurnComplete {
		t.Fatalf("Turn = %q, want complete", conv.Turn)
	}
}

func TestConversationReadPagesThroughWholeTranscript(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.fake.SetTranscriptPageSize(1)
	rig.sendAccepted(t, "first")
	id := rig.storedSessionID(t)
	for _, ev := range []*whagentpb.TranscriptEvent{
		readTestHostContext(1, "page: orders"),
		readTestMessage(events.EventTypeUserMessage, 1, "first"),
		readTestMessage(events.EventTypeAssistantMessage, 1, "reply one"),
		readTestMessage(events.EventTypeUserMessage, 2, "second"),
		readTestMessage(events.EventTypeAssistantMessage, 2, "reply two"),
	} {
		rig.fake.CommitTranscript(id, ev)
	}
	conv := readTestRead(t, rig.client)
	if conv.Turn != TurnComplete {
		t.Fatalf("Turn = %q, want complete: turn 2 has a reply", conv.Turn)
	}
	readTestExpectTexts(t, conv, "user: first", "assistant: reply one", "user: second", "assistant: reply two")
	// Five events at one per page, plus the empty page that ends the read.
	if n := rig.fake.Calls("ReadTranscript"); n < 5 {
		t.Fatalf("ReadTranscript calls = %d, want at least 5 pages", n)
	}
}

func TestConversationReadReplacedUntilTurnAccepted(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "first")
	rig.fake.EndSession(rig.storedSessionID(t), whagentpb.SessionState_SESSION_STATE_DONE)
	rig.fake.FailRPC("SendTurn", status.Error(codes.Unavailable, "down"))
	if res := rig.client.Send(context.Background(), conversationTestUser, Input{Text: "second"}); res.Outcome == OutcomeAccepted {
		t.Fatalf("Send = %+v, want a send that is not accepted", res)
	}
	conv := readTestRead(t, rig.client)
	if !conv.Replaced || conv.Turn != TurnComplete {
		t.Fatalf("Read = %+v, want replaced with no turn yet", conv)
	}
	rig.fake.FailRPC("SendTurn", nil)
	rig.sendAccepted(t, "third")
	conv = readTestRead(t, rig.client)
	if conv.Replaced || conv.Turn != TurnPending {
		t.Fatalf("Read after an accepted turn = %+v, want not replaced and pending", conv)
	}
}

func TestConversationReadMissingSessionIsReplaced(t *testing.T) {
	rig := newConversationTestRig(t)
	if err := rig.store.Put(context.Background(), conversationTestUser.ID, Record{
		SessionID: "fake-session-missing",
		Issuer:    conversationTestUser.Issuer,
		Subject:   conversationTestUser.Subject,
		Replaced:  true,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	conv := readTestRead(t, rig.client)
	if !conv.Replaced || conv.Turn != TurnComplete || len(conv.Messages) != 0 {
		t.Fatalf("Read = %+v, want replaced with no messages", conv)
	}
}

func TestConversationReadUnavailableIsNeverEmpty(t *testing.T) {
	t.Run("session read fails", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.sendAccepted(t, "hello")
		rig.fake.FailRPC("GetSession", status.Error(codes.Unavailable, "down"))
		readTestExpectUnavailable(t, rig.client)
		if !strings.Contains(rig.logs.String(), "conversation read unavailable") {
			t.Fatalf("logs = %q, want a read-unavailable record", rig.logs.String())
		}
	})
	t.Run("transcript read fails", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.sendAccepted(t, "hello")
		rig.fake.FailRPC("ReadTranscript", status.Error(codes.DeadlineExceeded, "slow"))
		readTestExpectUnavailable(t, rig.client)
	})
	t.Run("store read fails", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.sendAccepted(t, "hello")
		client := NewClientWithRPC(rig.fake, Config{Store: readTestGetFailStore{rig.store}})
		readTestExpectUnavailable(t, client)
	})
	t.Run("no rpc client", func(t *testing.T) {
		rig := newConversationTestRig(t)
		rig.sendAccepted(t, "hello")
		client := NewClientWithRPC(nil, Config{Store: rig.store})
		readTestExpectUnavailable(t, client)
	})
}
