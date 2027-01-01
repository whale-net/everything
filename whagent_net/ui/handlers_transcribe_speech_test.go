package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// This file guards the Testing section of the same-origin transcription
// route: sample audio reaches TranscribeSpeech byte-for-byte with its
// browser content type, auth/ownership matches POST /turns without calling
// the api, slow uploads and slow transcriptions outlive the server's
// 15-second limits only on this route, oversize/bad-type bodies are
// rejected, and neither logs nor spans nor temp files carry audio or text.

type fakeTranscribeSessionServer struct {
	whagentpb.UnimplementedSessionServiceServer

	mu          sync.Mutex
	session     *whagentpb.Session
	text        string
	err         error
	delay       time.Duration
	sendTurnErr error

	transcribeCalls int
	lastRequest     *whagentpb.TranscribeSpeechRequest
}

func (f *fakeTranscribeSessionServer) GetSession(context.Context, *whagentpb.GetSessionRequest) (*whagentpb.GetSessionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &whagentpb.GetSessionResponse{Session: f.session}, nil
}

func (f *fakeTranscribeSessionServer) GetSessionUsage(context.Context, *whagentpb.GetSessionUsageRequest) (*whagentpb.GetSessionUsageResponse, error) {
	return &whagentpb.GetSessionUsageResponse{Usage: &whagentpb.SessionUsage{TurnCap: 100, CostCapUsd: 1}}, nil
}

func (f *fakeTranscribeSessionServer) TranscribeSpeech(ctx context.Context, req *whagentpb.TranscribeSpeechRequest) (*whagentpb.TranscribeSpeechResponse, error) {
	f.mu.Lock()
	f.transcribeCalls++
	f.lastRequest = req
	text, err, delay := f.text, f.err, f.delay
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
	return &whagentpb.TranscribeSpeechResponse{Text: text}, nil
}

func (f *fakeTranscribeSessionServer) SendTurn(context.Context, *whagentpb.SendTurnRequest) (*whagentpb.SendTurnResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendTurnErr != nil {
		return nil, f.sendTurnErr
	}
	return &whagentpb.SendTurnResponse{Session: f.session}, nil
}

func (f *fakeTranscribeSessionServer) transcribeCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.transcribeCalls
}

func (f *fakeTranscribeSessionServer) lastTranscribeRequest() *whagentpb.TranscribeSpeechRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastRequest
}

func speechSampleBytes(t *testing.T, name string) []byte {
	t.Helper()
	path, err := runfiles.Rlocation("_main/whagent_net/llm/testdata/speech/" + name)
	require.NoError(t, err)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return b
}

func newTranscribeApp(t *testing.T, server *fakeTranscribeSessionServer) *App {
	t.Helper()
	return &App{
		auth:        devModeAuthenticator(t),
		session:     newBufconnUISessionClient(t, server),
		mcpProvider: newTestMCPProvider(t),
	}
}

func newTranscribeFixtureSession() *whagentpb.Session {
	id := uuid.New()
	now := timestamppb.New(time.Now())
	return &whagentpb.Session{
		SessionId:  id.String(),
		State:      whagentpb.SessionState_SESSION_STATE_RUNNING,
		Subject:    ownerSubject(),
		OnBehalfOf: ownerSubject(),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
}

func postTranscribeRecorder(t *testing.T, app *App, sessionID, contentType string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	wrapped := app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleTranscribeSpeech))
	req := httptest.NewRequest(http.MethodPost, "/sessions/"+sessionID+"/transcriptions", body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.SetPathValue("id", sessionID)
	w := httptest.NewRecorder()
	wrapped(w, req)
	return w
}

// TestHandleTranscribeSpeech_ForwardsSamplesByteForByte covers each sample
// sent with its browser content type (including codec parameters) reaching
// the api with identical bytes and type.
func TestHandleTranscribeSpeech_ForwardsSamplesByteForByte(t *testing.T) {
	cases := []struct {
		file        string
		contentType string
	}{
		{"sample.webm", "audio/webm"},
		{"sample.webm", "audio/webm;codecs=opus"},
		{"sample.m4a", "audio/mp4"},
	}
	for _, tc := range cases {
		t.Run(tc.file+" "+tc.contentType, func(t *testing.T) {
			session := newTranscribeFixtureSession()
			server := &fakeTranscribeSessionServer{session: session, text: "hello there"}
			app := newTranscribeApp(t, server)

			raw := speechSampleBytes(t, tc.file)
			w := postTranscribeRecorder(t, app, session.SessionId, tc.contentType, bytes.NewReader(raw))

			require.Equal(t, http.StatusOK, w.Code)
			var got struct {
				Text string `json:"text"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.Equal(t, "hello there", got.Text)

			req := server.lastTranscribeRequest()
			require.NotNil(t, req)
			require.Equal(t, session.SessionId, req.GetSessionId())
			require.Equal(t, raw, req.GetAudio())
			require.Equal(t, tc.contentType, req.GetMimeType())
		})
	}
}

// TestHandleTranscribeSpeech_GatesLikeSendTurn covers signed-out,
// non-owner and ended-session behavior against POST /turns' handling.
func TestHandleTranscribeSpeech_GatesLikeSendTurn(t *testing.T) {
	t.Run("signed out", func(t *testing.T) {
		session := newTranscribeFixtureSession()
		server := &fakeTranscribeSessionServer{session: session}
		app := &App{auth: newTestOIDCAuthenticator(t), session: newBufconnUISessionClient(t, server)}

		wTranscribe := postTranscribeRecorder(t, app, session.SessionId, "audio/webm", bytes.NewReader([]byte("x")))

		turnsWrapped := app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSendTurn))
		req := httptest.NewRequest(http.MethodPost, "/sessions/"+session.SessionId+"/turns", nil)
		req.SetPathValue("id", session.SessionId)
		wTurns := httptest.NewRecorder()
		turnsWrapped(wTurns, req)

		require.Equal(t, wTurns.Code, wTranscribe.Code)
		require.True(t, strings.HasPrefix(wTranscribe.Header().Get("Location"), "/auth/login"))
		require.True(t, strings.HasPrefix(wTurns.Header().Get("Location"), "/auth/login"))
		require.Equal(t, 0, server.transcribeCallCount())
	})

	t.Run("non-owner", func(t *testing.T) {
		session := newTranscribeFixtureSession()
		session.OnBehalfOf = nonOwnerSubject()
		server := &fakeTranscribeSessionServer{session: session}
		app := newTranscribeApp(t, server)

		wTranscribe := postTranscribeRecorder(t, app, session.SessionId, "audio/webm", bytes.NewReader([]byte("x")))

		wrapped := app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSendTurn))
		req := httptest.NewRequest(http.MethodPost, "/sessions/"+session.SessionId+"/turns", nil)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", session.SessionId)
		wTurns := httptest.NewRecorder()
		wrapped(wTurns, req)

		require.Equal(t, http.StatusForbidden, wTranscribe.Code)
		require.Equal(t, wTurns.Code, wTranscribe.Code)
		require.Equal(t, wTurns.Body.String(), wTranscribe.Body.String())
		require.Equal(t, 0, server.transcribeCallCount())
	})

	t.Run("ended session", func(t *testing.T) {
		session := newTranscribeFixtureSession()
		session.State = whagentpb.SessionState_SESSION_STATE_DONE
		apiErr := status.Error(codes.FailedPrecondition, "session is ended")
		server := &fakeTranscribeSessionServer{session: session, err: apiErr, sendTurnErr: apiErr}
		app := newTranscribeApp(t, server)

		w := postTranscribeRecorder(t, app, session.SessionId, "audio/webm", bytes.NewReader([]byte("x")))
		require.Equal(t, http.StatusConflict, w.Code)
		var got struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		require.Equal(t, "session is ended", got.Error)
		require.Equal(t, 1, server.transcribeCallCount())

		// POST /turns surfaces the same api-level rejection.
		wrapped := app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSendTurn))
		req := httptest.NewRequest(http.MethodPost, "/sessions/"+session.SessionId+"/turns", nil)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", session.SessionId)
		wTurns := httptest.NewRecorder()
		wrapped(wTurns, req)
		require.Contains(t, wTurns.Body.String(), "session is ended")
	})
}

func startTranscribeHTTPServer(t *testing.T, app *App, readTimeout, writeTimeout time.Duration, extraRoutes func(*http.ServeMux)) *httptest.Server {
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

// TestHandleTranscribeSpeech_SlowUploadAndTranscriptionOutliveServerLimits
// proves the route's connection deadlines are extended for a slow upload
// and a slow transcription while another route on the same server keeps
// the ordinary limits. Durations are scaled down for a fast test.
func TestHandleTranscribeSpeech_SlowUploadAndTranscriptionOutliveServerLimits(t *testing.T) {
	const (
		serverTimeout = 200 * time.Millisecond
		slowOperation = 600 * time.Millisecond
	)
	session := newTranscribeFixtureSession()
	server := &fakeTranscribeSessionServer{session: session, text: "ok"}
	app := newTranscribeApp(t, server)
	app.speechUploadTimeout = 2 * time.Second
	app.speechTranscriptionTimeout = 2 * time.Second

	srv := startTranscribeHTTPServer(t, app, serverTimeout, serverTimeout, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /test/slow-route", func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(slowOperation)
			w.WriteHeader(http.StatusOK)
		})
	})

	t.Run("slow upload", func(t *testing.T) {
		pr, pw := io.Pipe()
		go func() {
			defer pw.Close()
			chunk := bytes.Repeat([]byte("a"), 1024)
			for i := 0; i < 4; i++ {
				if _, err := pw.Write(chunk); err != nil {
					return
				}
				time.Sleep(150 * time.Millisecond)
			}
		}()
		defer pr.Close()

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/sessions/"+session.SessionId+"/transcriptions", pr)
		require.NoError(t, err)
		req.Header.Set("Content-Type", "audio/webm")
		resp, err := srv.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		body, _ := io.ReadAll(resp.Body)
		require.Contains(t, string(body), `"text":"ok"`)
	})

	t.Run("slow transcription", func(t *testing.T) {
		server.mu.Lock()
		server.delay = slowOperation
		server.mu.Unlock()

		resp, err := srv.Client().Post(srv.URL+"/sessions/"+session.SessionId+"/transcriptions", "audio/webm", bytes.NewReader([]byte("audio")))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		body, _ := io.ReadAll(resp.Body)
		require.Contains(t, string(body), `"text":"ok"`)
	})

	t.Run("other route keeps server limits", func(t *testing.T) {
		resp, err := srv.Client().Get(srv.URL + "/test/slow-route")
		if err == nil {
			defer resp.Body.Close()
			require.NotEqual(t, http.StatusOK, resp.StatusCode)
		}
	})
}

// TestHandleTranscribeSpeech_RejectsBadInput covers the 16 MiB limit and
// non-audio content types.
func TestHandleTranscribeSpeech_RejectsBadInput(t *testing.T) {
	session := newTranscribeFixtureSession()
	server := &fakeTranscribeSessionServer{session: session, text: "ok"}
	app := newTranscribeApp(t, server)

	t.Run("over 16 MiB", func(t *testing.T) {
		big := make([]byte, transcribeMaxAudioBytes+1)
		w := postTranscribeRecorder(t, app, session.SessionId, "audio/webm", bytes.NewReader(big))
		require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
		require.Equal(t, 0, server.transcribeCallCount())
	})

	t.Run("text/plain", func(t *testing.T) {
		w := postTranscribeRecorder(t, app, session.SessionId, "text/plain", strings.NewReader("hello"))
		require.Equal(t, http.StatusUnsupportedMediaType, w.Code)
		require.Equal(t, 0, server.transcribeCallCount())
	})
}

func spanAttributesText(spans tracetest.SpanStubs) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Name)
		for _, a := range s.Attributes {
			b.WriteString(string(a.Key))
			b.WriteString(a.Value.Emit())
		}
		for _, ev := range s.Events {
			b.WriteString(ev.Name)
			for _, a := range ev.Attributes {
				b.WriteString(string(a.Key))
				b.WriteString(a.Value.Emit())
			}
		}
	}
	return b.String()
}

// TestHandleTranscribeSpeech_NoAudioOrTranscriptInLogsSpansOrTempFiles
// proves the route never leaks audio or transcript text to logs or spans
// and never creates a temporary file.
func TestHandleTranscribeSpeech_NoAudioOrTranscriptInLogsSpansOrTempFiles(t *testing.T) {
	const (
		audioMarker      = "AUDIO-MARKER-9c1f"
		transcriptMarker = "TRANSCRIPT-MARKER-5b2e"
	)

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

	session := newTranscribeFixtureSession()
	server := &fakeTranscribeSessionServer{session: session, text: transcriptMarker}
	app := newTranscribeApp(t, server)

	wrapped := otelhttp.NewHandler(
		app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleTranscribeSpeech)),
		"transcribe-test",
	)

	req := httptest.NewRequest(http.MethodPost, "/sessions/"+session.SessionId+"/transcriptions", strings.NewReader(audioMarker))
	req.Header.Set("Content-Type", "audio/webm")
	req.SetPathValue("id", session.SessionId)
	w := httptest.NewRecorder()
	wrapped.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), transcriptMarker)

	// Error path too: the ERROR log must not carry audio or transcript.
	server.mu.Lock()
	server.err = status.Error(codes.Internal, "provider crashed")
	server.mu.Unlock()
	req2 := httptest.NewRequest(http.MethodPost, "/sessions/"+session.SessionId+"/transcriptions", strings.NewReader(audioMarker))
	req2.Header.Set("Content-Type", "audio/webm")
	req2.SetPathValue("id", session.SessionId)
	w2 := httptest.NewRecorder()
	wrapped.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusInternalServerError, w2.Code)

	require.NotContains(t, logBuf.String(), audioMarker)
	require.NotContains(t, logBuf.String(), transcriptMarker)
	require.NotContains(t, spanAttributesText(exp.GetSpans()), audioMarker)
	require.NotContains(t, spanAttributesText(exp.GetSpans()), transcriptMarker)

	entries, err := os.ReadDir(tmpDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

// TestHandleTranscribeSpeech_EmptyTextIsNoSpeech proves an empty transcript
// is a 200 with empty text, which the client shows as "no speech heard".
func TestHandleTranscribeSpeech_EmptyTextIsNoSpeech(t *testing.T) {
	session := newTranscribeFixtureSession()
	server := &fakeTranscribeSessionServer{session: session, text: ""}
	app := newTranscribeApp(t, server)

	w := postTranscribeRecorder(t, app, session.SessionId, "audio/webm", bytes.NewReader([]byte("audio")))
	require.Equal(t, http.StatusOK, w.Code)
	var got struct {
		Text  string `json:"text"`
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, "", got.Text)
	require.Equal(t, "", got.Error)
	require.Equal(t, 1, server.transcribeCallCount())
}

// TestHandleTranscribeSpeech_APIFailureStatuses proves the five distinct
// failure classes reach the client with separate HTTP statuses and the
// JSON {"error": "<plain sentence>"} body from mapAPIError.
func TestHandleTranscribeSpeech_APIFailureStatuses(t *testing.T) {
	cases := []struct {
		name       string
		code       codes.Code
		apiMessage string
		wantStatus int
		wantError  string
	}{
		{"not allowed", codes.PermissionDenied, "you do not control this session", http.StatusForbidden, "you do not control this session"},
		{"session ended", codes.FailedPrecondition, "session is ended", http.StatusConflict, "session is ended"},
		{"too large", codes.ResourceExhausted, "recording too large", http.StatusRequestEntityTooLarge, "Something went wrong. Please try again."},
		{"provider unavailable", codes.Unavailable, "provider down", http.StatusServiceUnavailable, "Something went wrong. Please try again."},
		{"timeout", codes.DeadlineExceeded, "transcription timed out", http.StatusGatewayTimeout, "Something went wrong. Please try again."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := newTranscribeFixtureSession()
			server := &fakeTranscribeSessionServer{session: session, err: status.Error(tc.code, tc.apiMessage)}
			app := newTranscribeApp(t, server)

			w := postTranscribeRecorder(t, app, session.SessionId, "audio/webm", bytes.NewReader([]byte("audio")))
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
