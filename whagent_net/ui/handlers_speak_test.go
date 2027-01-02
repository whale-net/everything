package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/whale-net/everything/libs/go/grpcauth"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

type fakeSpeakSessionServer struct {
	whagentpb.UnimplementedSessionServiceServer

	mu          sync.Mutex
	session     *whagentpb.Session
	audio       []byte
	mimeType    string
	nextOffset  int32
	done        bool
	err         error
	delay       time.Duration
	speakCalls  int
	lastRequest *whagentpb.SpeakReplyRequest
	authHeader  string
}

func (f *fakeSpeakSessionServer) GetSession(context.Context, *whagentpb.GetSessionRequest) (*whagentpb.GetSessionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &whagentpb.GetSessionResponse{Session: f.session}, nil
}

func (f *fakeSpeakSessionServer) SpeakReply(ctx context.Context, req *whagentpb.SpeakReplyRequest) (*whagentpb.SpeakReplyResponse, error) {
	f.mu.Lock()
	f.speakCalls++
	f.lastRequest = req
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if vals := md.Get("authorization"); len(vals) > 0 {
			f.authHeader = vals[0]
		}
	}
	audio, mimeType, nextOffset, done, err, delay := f.audio, f.mimeType, f.nextOffset, f.done, f.err, f.delay
	f.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return &whagentpb.SpeakReplyResponse{
		Audio:      audio,
		MimeType:   mimeType,
		NextOffset: nextOffset,
		Done:       done,
	}, nil
}

func (f *fakeSpeakSessionServer) speakCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.speakCalls
}

func (f *fakeSpeakSessionServer) lastSpeakRequest() *whagentpb.SpeakReplyRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastRequest
}

func (f *fakeSpeakSessionServer) lastAuthHeader() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.authHeader
}

func newSpeakBufconnClient(t *testing.T, server whagentpb.SessionServiceServer, extraOpts ...grpc.DialOption) *SessionClient {
	t.Helper()
	ctx := context.Background()

	lis := bufconn.Listen(bufSize)
	grpcServer := grpc.NewServer()
	whagentpb.RegisterSessionServiceServer(grpcServer, server)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)

	dialer := func(context.Context, string) (net.Conn, error) { return lis.Dial() }
	opts := append([]grpc.DialOption{grpc.WithContextDialer(dialer)}, extraOpts...)

	client, err := NewSessionClient(ctx, "passthrough:///bufnet", opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func newSpeakReplyTestApp(t *testing.T, server whagentpb.SessionServiceServer, extraOpts ...grpc.DialOption) *App {
	t.Helper()
	return &App{
		auth:        devModeAuthenticator(t),
		session:     newSpeakBufconnClient(t, server, extraOpts...),
		mcpProvider: newTestMCPProvider(t),
	}
}

func newSpeakReplyFixtureSession() *whagentpb.Session {
	return &whagentpb.Session{
		SessionId:  uuid.New().String(),
		State:      whagentpb.SessionState_SESSION_STATE_RUNNING,
		Subject:    ownerSubject(),
		OnBehalfOf: ownerSubject(),
	}
}

func postSpeakReply(t *testing.T, app *App, sessionID, eventID, contentType string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	wrapped := app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSpeakReply))
	req := httptest.NewRequest(http.MethodPost, "/sessions/"+sessionID+"/replies/"+eventID+"/speech", body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.SetPathValue("id", sessionID)
	req.SetPathValue("event_id", eventID)
	w := httptest.NewRecorder()
	wrapped(w, req)
	return w
}

func TestHandleSpeakReply_DefaultDeadlineCoversSynthesis(t *testing.T) {
	app := &App{}
	require.Equal(t, 75*time.Second, app.speechReplyDeadline())
}

func TestHandleSpeakReply_ReturnsAudioAndForwardsRequestAndToken(t *testing.T) {
	session := newSpeakReplyFixtureSession()
	eventID := uuid.New().String()
	server := &fakeSpeakSessionServer{
		session:    session,
		audio:      []byte("mp3-audio-bytes"),
		mimeType:   "audio/mpeg",
		nextOffset: 42,
		done:       false,
	}
	app := newSpeakReplyTestApp(t, server, grpcauth.NewUserTokenDialOption(grpcauth.AuthModeOIDC))

	w := postSpeakReply(t, app, session.SessionId, eventID, "application/json", strings.NewReader(`{"offset":7}`))

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, []byte("mp3-audio-bytes"), w.Body.Bytes())
	require.Equal(t, "audio/mpeg", w.Header().Get("Content-Type"))
	require.Equal(t, "42", w.Header().Get("X-Speech-Next-Offset"))
	require.Equal(t, "false", w.Header().Get("X-Speech-Done"))
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	req := server.lastSpeakRequest()
	require.NotNil(t, req)
	require.Equal(t, session.SessionId, req.GetSessionId())
	require.Equal(t, eventID, req.GetEventId())
	require.Equal(t, int32(7), req.GetOffset())
	require.Equal(t, "Bearer dev-token", server.lastAuthHeader())
}

func TestHandleSpeakReply_SignedOutMatchesSessionDetailAndSkipsAPI(t *testing.T) {
	session := newSpeakReplyFixtureSession()
	eventID := uuid.New().String()
	server := &fakeSpeakSessionServer{session: session}
	app := &App{
		auth:        newTestOIDCAuthenticator(t),
		session:     newSpeakBufconnClient(t, server),
		mcpProvider: newTestMCPProvider(t),
	}

	wSpeech := postSpeakReply(t, app, session.SessionId, eventID, "application/json", strings.NewReader(`{"offset":0}`))

	detailWrapped := app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSessionDetail))
	req := httptest.NewRequest(http.MethodGet, "/sessions/"+session.SessionId, nil)
	req.SetPathValue("id", session.SessionId)
	wDetail := httptest.NewRecorder()
	detailWrapped(wDetail, req)

	require.True(t, requestWasAuthBlocked(wSpeech))
	require.True(t, requestWasAuthBlocked(wDetail))
	require.Equal(t, wDetail.Code, wSpeech.Code)
	require.True(t, strings.HasPrefix(wDetail.Header().Get("Location"), "/auth/login?next="))
	require.True(t, strings.HasPrefix(wSpeech.Header().Get("Location"), "/auth/login?next="))
	require.Equal(t, 0, server.speakCallCount())
}

func TestHandleSpeakReply_NonOwnerReaderSucceeds(t *testing.T) {
	session := newSpeakReplyFixtureSession()
	session.OnBehalfOf = nonOwnerSubject()
	eventID := uuid.New().String()
	server := &fakeSpeakSessionServer{
		session:  session,
		audio:    []byte("audio"),
		mimeType: "audio/mpeg",
		done:     true,
	}
	app := newSpeakReplyTestApp(t, server)

	w := postSpeakReply(t, app, session.SessionId, eventID, "application/json", strings.NewReader(`{"offset":0}`))

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, 1, server.speakCallCount())
}

func startSpeakReplyHTTPServer(t *testing.T, app *App, readTimeout, writeTimeout time.Duration, extraRoutes func(*http.ServeMux)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	if extraRoutes != nil {
		extraRoutes(mux)
	}
	srv := httptest.NewUnstartedServer(otelhttp.NewHandler(mux, "whagent-net-ui"))
	srv.Config.ReadTimeout = readTimeout
	srv.Config.WriteTimeout = writeTimeout
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func TestHandleSpeakReply_SlowSynthesisOutlivesServerLimits(t *testing.T) {
	const (
		serverTimeout = 200 * time.Millisecond
		slowOperation = 600 * time.Millisecond
	)
	session := newSpeakReplyFixtureSession()
	eventID := uuid.New().String()
	server := &fakeSpeakSessionServer{
		session:  session,
		audio:    []byte("ok"),
		mimeType: "audio/mpeg",
		done:     true,
		delay:    slowOperation,
	}
	app := newSpeakReplyTestApp(t, server)
	app.speechReplyTimeout = 2 * time.Second

	srv := startSpeakReplyHTTPServer(t, app, serverTimeout, serverTimeout, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /test/slow-speak-route", func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(slowOperation)
			w.WriteHeader(http.StatusOK)
		})
	})

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/sessions/"+session.SessionId+"/replies/"+eventID+"/speech", strings.NewReader(`{"offset":0}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, []byte("ok"), body)

	otherResp, err := srv.Client().Get(srv.URL + "/test/slow-speak-route")
	if err == nil {
		defer otherResp.Body.Close()
		require.NotEqual(t, http.StatusOK, otherResp.StatusCode)
	}
}

func TestHandleSpeakReply_RejectsBadInput(t *testing.T) {
	session := newSpeakReplyFixtureSession()
	eventID := uuid.New().String()

	cases := []struct {
		name        string
		contentType string
		body        io.Reader
		wantStatus  int
	}{
		{"text/plain", "text/plain", strings.NewReader("hello"), http.StatusUnsupportedMediaType},
		{"form post", "application/x-www-form-urlencoded", strings.NewReader("offset=0"), http.StatusUnsupportedMediaType},
		{"text field", "application/json", strings.NewReader(`{"offset":0,"text":"speak this"}`), http.StatusBadRequest},
		{"invalid json", "application/json", strings.NewReader(`{"offset":`), http.StatusBadRequest},
		{"over 1 KiB", "application/json", strings.NewReader(`{"offset":0}` + strings.Repeat(" ", 2048)), http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &fakeSpeakSessionServer{session: session}
			app := newSpeakReplyTestApp(t, server)

			w := postSpeakReply(t, app, session.SessionId, eventID, tc.contentType, tc.body)

			require.Equal(t, tc.wantStatus, w.Code)
			var got struct {
				Error string `json:"error"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.NotEmpty(t, got.Error)
			require.Equal(t, 0, server.speakCallCount())
		})
	}
}

func TestHandleSpeakReply_FiveMiBResponsePasses(t *testing.T) {
	session := newSpeakReplyFixtureSession()
	eventID := uuid.New().String()
	audio := bytes.Repeat([]byte{0x5a}, 5<<20)
	server := &fakeSpeakSessionServer{
		session:    session,
		audio:      audio,
		mimeType:   "audio/mpeg",
		nextOffset: 0,
		done:       true,
	}
	app := newSpeakReplyTestApp(t, server)

	w := postSpeakReply(t, app, session.SessionId, eventID, "application/json", strings.NewReader(`{"offset":0}`))

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, len(audio), w.Body.Len())
	require.True(t, bytes.Equal(audio, w.Body.Bytes()))
}

func TestHandleSpeakReply_APIFailureStatuses(t *testing.T) {
	session := newSpeakReplyFixtureSession()
	eventID := uuid.New().String()
	cases := []struct {
		name       string
		code       codes.Code
		apiMessage string
		wantStatus int
		wantError  string
	}{
		{"not found", codes.NotFound, "reply not found", http.StatusNotFound, "reply not found"},
		{"no provider", codes.FailedPrecondition, "no qualifying provider", http.StatusConflict, "no qualifying provider"},
		{"unavailable", codes.Unavailable, "provider down", http.StatusServiceUnavailable, "Something went wrong. Please try again."},
		{"timeout", codes.DeadlineExceeded, "synthesis timed out", http.StatusGatewayTimeout, "Something went wrong. Please try again."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &fakeSpeakSessionServer{session: session, err: status.Error(tc.code, tc.apiMessage)}
			app := newSpeakReplyTestApp(t, server)

			w := postSpeakReply(t, app, session.SessionId, eventID, "application/json", strings.NewReader(`{"offset":0}`))
			require.Equal(t, tc.wantStatus, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			var got struct {
				Error string `json:"error"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.Equal(t, tc.wantError, got.Error)
			require.NotEmpty(t, got.Error)
		})
	}
}

func TestHandleSpeakReply_NoAudioInLogsSpansOrTempFiles(t *testing.T) {
	const audioMarker = "AUDIO-MARKER-9c1f-speak"
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)

	var logBuf bytes.Buffer
	prevLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prevLog) })

	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		_ = tp.Shutdown(context.Background())
	})

	session := newSpeakReplyFixtureSession()
	eventID := uuid.New().String()
	server := &fakeSpeakSessionServer{
		session:    session,
		audio:      []byte(audioMarker),
		mimeType:   "audio/mpeg",
		nextOffset: 1,
		done:       false,
	}
	app := newSpeakReplyTestApp(t, server)

	wrapped := otelhttp.NewHandler(
		app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSpeakReply)),
		"speak-reply-test",
	)

	req := httptest.NewRequest(http.MethodPost, "/sessions/"+session.SessionId+"/replies/"+eventID+"/speech", strings.NewReader(`{"offset":0}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", session.SessionId)
	req.SetPathValue("event_id", eventID)
	w := httptest.NewRecorder()
	wrapped.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, audioMarker, w.Body.String())

	server.mu.Lock()
	server.err = status.Error(codes.Internal, "synthesis crashed")
	server.mu.Unlock()
	req2 := httptest.NewRequest(http.MethodPost, "/sessions/"+session.SessionId+"/replies/"+eventID+"/speech", strings.NewReader(`{"offset":0}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.SetPathValue("id", session.SessionId)
	req2.SetPathValue("event_id", eventID)
	w2 := httptest.NewRecorder()
	wrapped.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusInternalServerError, w2.Code)

	require.NotContains(t, logBuf.String(), audioMarker)
	require.NotContains(t, spanAttributesText(exp.GetSpans()), audioMarker)

	entries, err := os.ReadDir(tmpDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}
