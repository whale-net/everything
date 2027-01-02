package conversation

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// followResult is what a Follow call returned.
type followResult struct {
	state TurnState
	err   error
}

// followAsync runs Follow for conversationTestUser in the background.
func followAsync(ctx context.Context, client *Client) <-chan followResult {
	ch := make(chan followResult, 1)
	go func() {
		state, err := client.Follow(ctx, conversationTestUser)
		ch <- followResult{state: state, err: err}
	}()
	return ch
}

// followWaitFor polls cond until it holds, failing the test after five seconds.
func followWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// followExpect waits for a Follow result and fails unless it is want with no error.
func followExpect(t *testing.T, ch <-chan followResult, want TurnState) {
	t.Helper()
	select {
	case got := <-ch:
		if got.err != nil || got.state != want {
			t.Fatalf("Follow = %q, %v; want %q, nil", got.state, got.err, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Follow did not return")
	}
}

// TestConversationFollowIdleOpensNoStream checks Follow returns at once, with
// no stream, when no turn is in flight.
func TestConversationFollowIdleOpensNoStream(t *testing.T) {
	rig := newConversationTestRig(t)
	state, err := rig.client.Follow(context.Background(), conversationTestUser)
	if err != nil || state != TurnComplete {
		t.Fatalf("Follow with no conversation = %q, %v; want complete, nil", state, err)
	}
	rig.sendAccepted(t, "hello")
	rig.fake.CommitTranscript(rig.storedSessionID(t), readTestMessage(events.EventTypeAssistantMessage, 1, "hi there"))
	state, err = rig.client.Follow(context.Background(), conversationTestUser)
	if err != nil || state != TurnComplete {
		t.Fatalf("Follow after the reply = %q, %v; want complete, nil", state, err)
	}
	if n := rig.fake.Calls("StreamEvents"); n != 0 {
		t.Fatalf("StreamEvents calls = %d, want 0", n)
	}
	if n := rig.fake.OpenStreams(); n != 0 {
		t.Fatalf("open streams = %d, want 0", n)
	}
}

// TestConversationFollowReplyArrivesOverStream checks a pending turn is
// followed over the stream, and its stream is closed once the reply lands.
func TestConversationFollowReplyArrivesOverStream(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	sid := rig.storedSessionID(t)
	done := followAsync(context.Background(), rig.client)
	followWaitFor(t, "one open stream", func() bool { return rig.fake.OpenStreams() == 1 })
	rig.fake.CommitTranscript(sid, readTestMessage(events.EventTypeAssistantMessage, 1, "the reply"))
	followExpect(t, done, TurnComplete)
	followWaitFor(t, "no open streams after the turn", func() bool { return rig.fake.OpenStreams() == 0 })
}

// TestConversationFollowFailureEndsTurn checks a failed turn ends the follow
// with TurnFailed rather than waiting for a reply that will not come.
func TestConversationFollowFailureEndsTurn(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	sid := rig.storedSessionID(t)
	done := followAsync(context.Background(), rig.client)
	followWaitFor(t, "one open stream", func() bool { return rig.fake.OpenStreams() == 1 })
	rig.fake.CommitTranscript(sid, readTestEvent(events.EventTypeFailure, 1))
	followExpect(t, done, TurnFailed)
	followWaitFor(t, "no open streams after the failure", func() bool { return rig.fake.OpenStreams() == 0 })
}

// TestConversationFollowSessionEndedWithoutReply checks a session that ends
// with no reply ends the follow as failed, not pending.
func TestConversationFollowSessionEndedWithoutReply(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	sid := rig.storedSessionID(t)
	done := followAsync(context.Background(), rig.client)
	followWaitFor(t, "one open stream", func() bool { return rig.fake.OpenStreams() == 1 })
	rig.fake.EndSession(sid, whagentpb.SessionState_SESSION_STATE_DONE)
	followExpect(t, done, TurnFailed)
	followWaitFor(t, "no open streams after the session ends", func() bool { return rig.fake.OpenStreams() == 0 })
}

// TestConversationFollowStreamUnavailableFallsBackToPolling checks the reply
// still arrives when StreamEvents is unavailable, and that the fallback is
// logged without any message text.
func TestConversationFollowStreamUnavailableFallsBackToPolling(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.client.pollEvery = 5 * time.Millisecond
	rig.sendAccepted(t, "hello")
	sid := rig.storedSessionID(t)
	rig.fake.FailRPC("StreamEvents", status.Error(codes.Unavailable, "stream down"))
	done := followAsync(context.Background(), rig.client)
	followWaitFor(t, "a transcript poll", func() bool { return rig.fake.Calls("ReadTranscript") >= 2 })
	rig.fake.CommitTranscript(sid, readTestMessage(events.EventTypeAssistantMessage, 1, "the reply"))
	followExpect(t, done, TurnComplete)
	if n := rig.fake.Calls("StreamEvents"); n != 1 {
		t.Fatalf("StreamEvents calls = %d, want 1 (no retry)", n)
	}
	logs := rig.logs.String()
	if !strings.Contains(logs, "conversation stream unavailable") || !strings.Contains(logs, "level=WARN") {
		t.Fatalf("logs = %q, want a WARN fallback record", logs)
	}
	if strings.Contains(logs, "hello") || strings.Contains(logs, "the reply") {
		t.Fatalf("logs = %q, want no message text", logs)
	}
}

// TestConversationFollowCancelClosesStream checks a cancelled follow closes
// its stream and returns the context error.
func TestConversationFollowCancelClosesStream(t *testing.T) {
	rig := newConversationTestRig(t)
	rig.sendAccepted(t, "hello")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := followAsync(ctx, rig.client)
	followWaitFor(t, "one open stream", func() bool { return rig.fake.OpenStreams() == 1 })
	cancel()
	select {
	case got := <-done:
		if got.err == nil {
			t.Fatalf("Follow after cancel = %q, nil; want an error", got.state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Follow did not return after cancel")
	}
	followWaitFor(t, "no open streams after cancel", func() bool { return rig.fake.OpenStreams() == 0 })
}
