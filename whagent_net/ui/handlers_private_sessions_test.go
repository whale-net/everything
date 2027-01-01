package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/ui/components"
)

// privateDeniedUISessionServer answers every session read RPC the way api
// does for a private session the caller cannot read: NOT_FOUND, no content.
type privateDeniedUISessionServer struct {
	whagentpb.UnimplementedSessionServiceServer
}

func (f *privateDeniedUISessionServer) GetSession(context.Context, *whagentpb.GetSessionRequest) (*whagentpb.GetSessionResponse, error) {
	return nil, status.Error(codes.NotFound, "session not found")
}

func (f *privateDeniedUISessionServer) ReadTranscript(context.Context, *whagentpb.ReadTranscriptRequest) (*whagentpb.ReadTranscriptResponse, error) {
	return nil, status.Error(codes.NotFound, "session not found")
}

func (f *privateDeniedUISessionServer) GetSessionUsage(context.Context, *whagentpb.GetSessionUsageRequest) (*whagentpb.GetSessionUsageResponse, error) {
	return nil, status.Error(codes.NotFound, "session not found")
}

// TestHandleSessionDetail_PrivateSessionNotFoundIsReportedAsNotFound covers
// the web UI read path: api's NOT_FOUND for a private session (or any other
// session the caller cannot read) must surface as not found, not a generic
// internal error.
func TestHandleSessionDetail_PrivateSessionNotFoundIsReportedAsNotFound(t *testing.T) {
	app := &App{
		auth:    devModeAuthenticator(t),
		session: newBufconnUISessionClient(t, &privateDeniedUISessionServer{}),
	}

	w := renderSessionDetail(t, app, uuid.New())

	require.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
}

// TestHandleSessionEvents_PrivateSessionDeniedWritesNoTranscript covers the
// live-update SSE path: when api denies the session, a broker delivery must
// not render or send any transcript content.
func TestHandleSessionEvents_PrivateSessionDeniedWritesNoTranscript(t *testing.T) {
	sessionID := uuid.New()
	app := &App{
		auth:    devModeAuthenticator(t),
		session: newBufconnUISessionClient(t, &privateDeniedUISessionServer{}),
	}
	transport := &fakeLiveTransport{}
	app.sseHub = newLiveTestHub(transport)
	defer app.sseHub.Close()

	req := httptest.NewRequest(http.MethodGet, "/sessions/"+sessionID.String()+"/events", nil)
	req.SetPathValue("id", sessionID.String())
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		app.handleSessionEvents(w, req)
		close(done)
	}()

	waitForLiveHandlerRegistered(t, transport, time.Second)
	time.Sleep(30 * time.Millisecond)
	topic := events.RoutingKey(sessionID, events.EventTypeUserMessage)
	transport.deliver(topic)
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	body := w.Body.String()
	assert.NotContains(t, body, "private transcript payload")
	assert.NotContains(t, body, swapTarget(topic, components.TranscriptSSERegion), "a denied live transcript stream must emit no swaps")
}

// TestHandleSessionUsageEvents_PrivateSessionDeniedWritesNoUsage mirrors
// the live usage panel path.
func TestHandleSessionUsageEvents_PrivateSessionDeniedWritesNoUsage(t *testing.T) {
	sessionID := uuid.New()
	app := &App{
		auth:    devModeAuthenticator(t),
		session: newBufconnUISessionClient(t, &privateDeniedUISessionServer{}),
	}
	transport := &fakeLiveTransport{}
	app.sseHub = newLiveTestHub(transport)
	defer app.sseHub.Close()

	req := httptest.NewRequest(http.MethodGet, "/sessions/"+sessionID.String()+"/usage-events", nil)
	req.SetPathValue("id", sessionID.String())
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		app.handleSessionUsageEvents(w, req)
		close(done)
	}()

	waitForLiveHandlerRegistered(t, transport, time.Second)
	time.Sleep(30 * time.Millisecond)
	topic := events.RoutingKey(sessionID, events.EventTypeAssistantMessage)
	transport.deliver(topic)
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	body := w.Body.String()
	assert.False(t, strings.Contains(body, swapTarget(topic, components.UsageSSERegion)), "a denied live usage stream must emit no swaps")
}
