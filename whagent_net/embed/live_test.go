package embed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/conversation"
	"github.com/whale-net/everything/whagent_net/events"
)

// liveTestPath is the live route for the test mount's prefix.
const liveTestPath = "/assistant/conversation/live"

// liveTestWaitFor polls cond until it holds, failing the test after five seconds.
func liveTestWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// liveTestSendPending sends one message so the user's turn is in flight.
func liveTestSendPending(t *testing.T, mux http.Handler) {
	t.Helper()
	if rec := convPanelSend(mux, "hello"); rec.Code != http.StatusOK {
		t.Fatalf("send status = %d, want 200", rec.Code)
	}
}

// TestConvLiveIdleReturnsAtOnce checks a conversation with no turn in flight
// answers at once and opens no stream.
func TestConvLiveIdleReturnsAtOnce(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, liveTestPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "hx-get") {
		t.Fatalf("idle body asks for a live reply: %s", rec.Body.String())
	}
	if n := fake.Calls("StreamEvents"); n != 0 {
		t.Fatalf("StreamEvents calls = %d, want 0", n)
	}
	if n := fake.OpenStreams(); n != 0 {
		t.Fatalf("open streams = %d, want 0", n)
	}
}

// TestConvLiveReplyArrivesWithoutUserAction checks a pending turn's reply
// replaces the body with no user action, and the stream closes afterwards.
func TestConvLiveReplyArrivesWithoutUserAction(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)
	liveTestSendPending(t, mux)
	sid := fake.Sessions()[0]

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, liveTestPath, nil))
		done <- rec
	}()
	liveTestWaitFor(t, "one open stream", func() bool { return fake.OpenStreams() == 1 })
	convPanelCommit(fake, sid, 1, events.EventTypeAssistantMessage, "the reply")

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("live request did not return after the reply")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "the reply") || !strings.Contains(body, `data-role="assistant"`) {
		t.Fatalf("body = %s, want the reply", body)
	}
	if strings.Contains(body, "hx-get") {
		t.Fatalf("body still asks for a live reply after the turn ended: %s", body)
	}
	liveTestWaitFor(t, "no open streams after the turn", func() bool { return fake.OpenStreams() == 0 })
}

// TestConvLiveStreamUnavailableStillShowsReply checks the reply appears when
// StreamEvents is unavailable and the transcript is still readable.
func TestConvLiveStreamUnavailableStillShowsReply(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)
	liveTestSendPending(t, mux)
	sid := fake.Sessions()[0]
	fake.FailRPC("StreamEvents", status.Error(codes.Unavailable, "stream down"))

	before := fake.Calls("ReadTranscript")
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, liveTestPath, nil))
		done <- rec
	}()
	liveTestWaitFor(t, "transcript polling", func() bool { return fake.Calls("ReadTranscript") >= before+2 })
	convPanelCommit(fake, sid, 1, events.EventTypeAssistantMessage, "the reply")

	select {
	case rec := <-done:
		if !strings.Contains(rec.Body.String(), "the reply") {
			t.Fatalf("body = %s, want the reply", rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("live request did not return after the reply")
	}
}

// TestConvLiveBoundedWhileTurnPending checks a turn still pending at the wait
// bound returns still pending, so the panel asks again, and closes its stream.
func TestConvLiveBoundedWhileTurnPending(t *testing.T) {
	saved := liveFollowWait
	liveFollowWait = 50 * time.Millisecond
	defer func() { liveFollowWait = saved }()

	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)
	liveTestSendPending(t, mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, liveTestPath, nil))
	if !strings.Contains(rec.Body.String(), `hx-get="`+liveTestPath+`"`) {
		t.Fatalf("body = %s, want a live request to re-arm", rec.Body.String())
	}
	liveTestWaitFor(t, "no open streams after the bound", func() bool { return fake.OpenStreams() == 0 })
}

// TestConvLiveBrowserLeaveClosesStream checks a browser that goes away ends
// the request and closes its stream.
func TestConvLiveBrowserLeaveClosesStream(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)
	liveTestSendPending(t, mux)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, liveTestPath, nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		mux.ServeHTTP(httptest.NewRecorder(), req)
		close(done)
	}()
	liveTestWaitFor(t, "one open stream", func() bool { return fake.OpenStreams() == 1 })
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("live request did not return after the browser left")
	}
	liveTestWaitFor(t, "no open streams after the browser left", func() bool { return fake.OpenStreams() == 0 })
}

// TestConvLiveDefaultWaitIs25s checks the live request's bound is 25 seconds,
// so a held request ends before a host's usual write timeout.
func TestConvLiveDefaultWaitIs25s(t *testing.T) {
	if liveFollowWait != 25*time.Second {
		t.Fatalf("liveFollowWait = %s, want 25s", liveFollowWait)
	}
}

// TestConvLiveCloseAbortsInFlightRequest checks the panel's Close button
// aborts the pending live request, so its stream closes when the panel closes.
func TestConvLiveCloseAbortsInFlightRequest(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assistant/panel", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "wa-orb-close") {
		t.Fatalf("panel has no Close button: %s", body)
	}
	if !strings.Contains(body, "getElementById('wa-orb-messages')") || !strings.Contains(body, "'htmx:abort'") {
		t.Fatalf("Close does not abort the live request: %s", body)
	}
}
