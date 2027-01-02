//go:build integration

package handlers_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"github.com/openai/openai-go/v2/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/speechtext"
)

type speakIntegrationProvider struct {
	mu    sync.Mutex
	calls int
	reqs  []llm.SynthesisRequest
	fn    func(context.Context, llm.SynthesisRequest) (llm.SynthesisResult, error)
}

func (p *speakIntegrationProvider) Transcribe(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
	return llm.TranscriptionResult{}, fmt.Errorf("transcription not stubbed")
}

func (p *speakIntegrationProvider) Synthesize(ctx context.Context, req llm.SynthesisRequest) (llm.SynthesisResult, error) {
	p.mu.Lock()
	p.calls++
	p.reqs = append(p.reqs, req)
	fn := p.fn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	gen := "gen-speak-default"
	return llm.SynthesisResult{
		Audio:        []byte("speak-audio"),
		MimeType:     "audio/mpeg",
		GenerationID: &gen,
	}, nil
}

func (p *speakIntegrationProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *speakIntegrationProvider) requests() []llm.SynthesisRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]llm.SynthesisRequest, len(p.reqs))
	copy(out, p.reqs)
	return out
}

func speakIntegrationAppendEvent(t *testing.T, ctx context.Context, store *session.Store, sessionID uuid.UUID, turn int, eventType string, payload any) events.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	ev, err := store.Transcript().Append(ctx, sessionID, turn, eventType, raw)
	require.NoError(t, err)
	return ev
}

func speakIntegrationAppendReply(t *testing.T, ctx context.Context, store *session.Store, sessionID uuid.UUID, content string) events.Event {
	t.Helper()
	return speakIntegrationAppendEvent(t, ctx, store, sessionID, 1, events.EventTypeAssistantMessage, map[string]any{
		"role":    "assistant",
		"content": content,
	})
}

func TestSpeakReply_AuthorizationParityWithReadTranscript(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	bob := session.Subject{Iss: testIssuer, Sub: "bob", Kind: session.SubjectKindHuman}
	aliceCtx := ctxAs(humanClaims("alice"))
	provider := &speakIntegrationProvider{}
	f.srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/tts"})

	runningAlice := f.createSession(t, ctx, def, alice, session.StatusRunning)
	reply := speakIntegrationAppendReply(t, ctx, f.store, runningAlice.SessionID, "stored reply")

	privateBob := &session.Session{
		SessionID:       uuid.New(),
		Subject:         bob,
		OnBehalfOf:      bob,
		AgentID:         def.AgentID,
		Model:           "test-model",
		Status:          session.StatusRunning,
		PrivateSessions: true,
	}
	require.NoError(t, f.store.Sessions().Create(ctx, privateBob))
	require.NoError(t, f.store.AgentDefinitions().AssignToSession(ctx, privateBob.SessionID, def.ID))
	privateReply := speakIntegrationAppendReply(t, ctx, f.store, privateBob.SessionID, "private reply")

	cases := []struct {
		name      string
		ctx       context.Context
		sessionID string
		eventID   string
		useClaims bool
		wantCode  codes.Code
	}{
		{
			name:      "missing identity",
			ctx:       context.Background(),
			sessionID: runningAlice.SessionID.String(),
			eventID:   reply.EventID.String(),
			useClaims: true,
			wantCode:  codes.Unauthenticated,
		},
		{
			name:      "unknown session",
			ctx:       aliceCtx,
			sessionID: uuid.NewString(),
			eventID:   uuid.NewString(),
			wantCode:  codes.NotFound,
		},
		{
			name:      "malformed session id",
			ctx:       aliceCtx,
			sessionID: "not-a-uuid",
			eventID:   reply.EventID.String(),
			wantCode:  codes.InvalidArgument,
		},
		{
			name:      "private session caller cannot read",
			ctx:       aliceCtx,
			sessionID: privateBob.SessionID.String(),
			eventID:   privateReply.EventID.String(),
			wantCode:  codes.NotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeProvider := provider.callCount()
			beforeRows := speechIntegrationTotalRows(t, ctx, f.db)

			callRead := func(ctx context.Context) error {
				_, err := f.srv.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: tc.sessionID})
				return err
			}
			callSpeak := func(ctx context.Context) error {
				_, err := f.srv.SpeakReply(ctx, &pb.SpeakReplyRequest{SessionId: tc.sessionID, EventId: tc.eventID})
				return err
			}
			if tc.useClaims {
				callRead = func(ctx context.Context) error {
					_, err := handlers.RequireClaimsUnaryInterceptor(ctx, &pb.ReadTranscriptRequest{}, &grpc.UnaryServerInfo{FullMethod: "/whagent.v1.SessionService/ReadTranscript"}, func(ctx context.Context, _ interface{}) (interface{}, error) {
						return f.srv.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: tc.sessionID})
					})
					return err
				}
				callSpeak = func(ctx context.Context) error {
					_, err := handlers.RequireClaimsUnaryInterceptor(ctx, &pb.SpeakReplyRequest{}, &grpc.UnaryServerInfo{FullMethod: "/whagent.v1.SessionService/SpeakReply"}, func(ctx context.Context, _ interface{}) (interface{}, error) {
						return f.srv.SpeakReply(ctx, &pb.SpeakReplyRequest{SessionId: tc.sessionID, EventId: tc.eventID})
					})
					return err
				}
			}

			readErr := callRead(tc.ctx)
			speakErr := callSpeak(tc.ctx)
			require.Error(t, readErr)
			require.Error(t, speakErr)
			assert.Equal(t, tc.wantCode, status.Code(speakErr))
			assert.Equal(t, status.Code(readErr), status.Code(speakErr))
			assert.Equal(t, status.Convert(readErr).Message(), status.Convert(speakErr).Message())
			assert.Equal(t, beforeProvider, provider.callCount(), "no provider request may be made")
			assert.Equal(t, beforeRows, speechIntegrationTotalRows(t, ctx, f.db), "no speech_usage row may be written")
		})
	}
}

func TestSpeakReply_RejectsNonReplyTargetsAndBadInput(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	aliceCtx := ctxAs(humanClaims("alice"))
	sess := f.createSession(t, ctx, def, alice, session.StatusRunning)
	otherSess := f.createSession(t, ctx, def, alice, session.StatusRunning)
	provider := &speakIntegrationProvider{}
	f.srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/tts"})

	userEvent := speakIntegrationAppendEvent(t, ctx, f.store, sess.SessionID, 1, events.EventTypeUserMessage, map[string]any{
		"role": "user", "content": "hello",
	})
	toolEvent := speakIntegrationAppendEvent(t, ctx, f.store, sess.SessionID, 1, events.EventTypeToolResult+":0", map[string]any{
		"content": "tool output",
	})
	toolOnlyEvent := speakIntegrationAppendEvent(t, ctx, f.store, sess.SessionID, 1, events.EventTypeAssistantMessage, map[string]any{
		"role": "assistant", "tool_calls": []map[string]any{{"id": "1", "name": "search"}},
	})
	replyEvent := speakIntegrationAppendReply(t, ctx, f.store, sess.SessionID, "hello world")
	otherReply := speakIntegrationAppendReply(t, ctx, f.store, otherSess.SessionID, "other session reply")

	cases := []struct {
		name     string
		eventID  string
		offset   int32
		wantCode codes.Code
	}{
		{"user message", userEvent.EventID.String(), 0, codes.NotFound},
		{"tool event", toolEvent.EventID.String(), 0, codes.NotFound},
		{"tool-only assistant message", toolOnlyEvent.EventID.String(), 0, codes.NotFound},
		{"unknown event id", uuid.NewString(), 0, codes.NotFound},
		{"event of another session", otherReply.EventID.String(), 0, codes.NotFound},
		{"malformed event id", "not-a-uuid", 0, codes.InvalidArgument},
		{"negative offset", replyEvent.EventID.String(), -1, codes.InvalidArgument},
		{"offset past the end", replyEvent.EventID.String(), 100, codes.InvalidArgument},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeProvider := provider.callCount()
			beforeRows := speechIntegrationTotalRows(t, ctx, f.db)
			resp, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
				SessionId: sess.SessionID.String(),
				EventId:   tc.eventID,
				Offset:    tc.offset,
			})
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, tc.wantCode, status.Code(err))
			assert.Equal(t, beforeProvider, provider.callCount())
			assert.Equal(t, beforeRows, speechIntegrationTotalRows(t, ctx, f.db))
		})
	}
}

func TestSpeakReply_SuccessRecordsRowAndLeavesSessionUsageUnchanged(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	sess := f.createSession(t, ctx, def, alice, session.StatusRunning)
	require.NoError(t, f.store.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 1, Model: "test-model", CostUSD: 0.12,
	}))
	aliceCtx := ctxAs(humanClaims("alice"))
	bobCtx := ctxAs(humanClaims("bob"))

	beforeUsage, err := f.srv.GetSessionUsage(aliceCtx, &pb.GetSessionUsageRequest{SessionId: sess.SessionID.String()})
	require.NoError(t, err)
	require.Equal(t, int32(1), beforeUsage.GetUsage().GetTurnsUsed())
	require.InDelta(t, 0.12, beforeUsage.GetUsage().GetCostUsd(), 1e-9)

	reply := speakIntegrationAppendReply(t, ctx, f.store, sess.SessionID, "Hello there, reader.")
	spoken, isReply, err := speechtext.Text(reply.Type, reply.Payload)
	require.NoError(t, err)
	require.True(t, isReply)

	audio := []byte("mp3-bytes-success")
	var gotBody map[string]any
	var hits int
	providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("X-Generation-Id", "gen-tts-success")
		_, _ = w.Write(audio)
	}))
	defer providerSrv.Close()
	f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{
		SpeechModel: "test/tts-model",
		Voice:       "af_heart",
	})

	resp, err := f.srv.SpeakReply(bobCtx, &pb.SpeakReplyRequest{
		SessionId: sess.SessionID.String(),
		EventId:   reply.EventID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, audio, resp.GetAudio())
	assert.Equal(t, "audio/mpeg", resp.GetMimeType())
	assert.True(t, resp.GetDone())
	assert.Equal(t, int32(len([]rune(spoken))), resp.GetNextOffset())
	assert.Equal(t, 1, hits)

	assert.Equal(t, "test/tts-model", gotBody["model"])
	assert.Equal(t, "af_heart", gotBody["voice"])
	assert.Equal(t, spoken, gotBody["input"])
	assert.Equal(t, "mp3", gotBody["response_format"])
	_, hasProvider := gotBody["provider"]
	assert.False(t, hasProvider, "provider restriction must be off by default")

	rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
	require.Len(t, rows, 1)
	row := rows[0]
	assert.Equal(t, sess.SessionID, row.SessionID)
	assert.Equal(t, def.ID, row.AgentDefinitionID)
	assert.Equal(t, testIssuer, row.PayerIss)
	assert.Equal(t, "bob", row.PayerSub, "the reader, not the session owner, is the payer")
	assert.Equal(t, session.TextToSpeech, row.Direction)
	assert.Equal(t, "test/tts-model", row.Model)
	require.NotNil(t, row.GenerationID)
	assert.Equal(t, "gen-tts-success", *row.GenerationID)
	assert.Nil(t, row.CostUSD)
	assert.Nil(t, row.UnknownCostFlaggedAt)

	afterUsage, err := f.srv.GetSessionUsage(aliceCtx, &pb.GetSessionUsageRequest{SessionId: sess.SessionID.String()})
	require.NoError(t, err)
	assert.Equal(t, beforeUsage.GetUsage().GetTurnsUsed(), afterUsage.GetUsage().GetTurnsUsed())
	assert.Equal(t, beforeUsage.GetUsage().GetCostUsd(), afterUsage.GetUsage().GetCostUsd())
	assert.Equal(t, beforeUsage.GetUsage().GetTurnCap(), afterUsage.GetUsage().GetTurnCap())
	assert.Equal(t, beforeUsage.GetUsage().GetCostCapUsd(), afterUsage.GetUsage().GetCostCapUsd())
	assert.Equal(t, int32(1), afterUsage.GetUsage().GetTurnsUsed())
	assert.InDelta(t, 0.12, afterUsage.GetUsage().GetCostUsd(), 1e-9)
	assert.Equal(t, int32(10), afterUsage.GetUsage().GetTurnCap())
	assert.InDelta(t, 2.5, afterUsage.GetUsage().GetCostCapUsd(), 1e-9)
}

func TestSpeakReply_FollowsNextOffsetOnePartPerRequest(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	aliceCtx := ctxAs(humanClaims("alice"))
	sess := f.createSession(t, ctx, def, alice, session.StatusRunning)

	secretCode := "secretSpeakCodeToken"
	content := strings.Repeat("First paragraph with enough words to be split across several spoken parts. ", 3) +
		"\n\n```go\nfunc " + secretCode + "() { panic(\"never read\") }\n```\n\n" +
		strings.Repeat("Second paragraph after the code block that also keeps going with more words. ", 3)
	reply := speakIntegrationAppendReply(t, ctx, f.store, sess.SessionID, content)
	spoken, isReply, err := speechtext.Text(reply.Type, reply.Payload)
	require.NoError(t, err)
	require.True(t, isReply)
	require.Contains(t, spoken, "Code is on screen.")
	require.NotContains(t, spoken, secretCode)

	const maxChars = 120
	provider := &speakIntegrationProvider{
		fn: func(_ context.Context, req llm.SynthesisRequest) (llm.SynthesisResult, error) {
			require.LessOrEqual(t, len([]rune(req.Text)), maxChars)
			require.NotEmpty(t, req.Text)
			gen := "gen-speak-part"
			return llm.SynthesisResult{Audio: []byte("mp3-part"), MimeType: "audio/mpeg", GenerationID: &gen}, nil
		},
	}
	f.srv.SetSpeechClient(provider, handlers.SpeechConfig{
		SpeechModel: "test/tts-paginate",
		Voice:       "af_heart",
		MaxChars:    maxChars,
	})

	var parts []string
	offset := int32(0)
	done := false
	for i := 0; i < 100 && !done; i++ {
		resp, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
			Offset:    offset,
		})
		require.NoError(t, err)
		assert.NotEmpty(t, resp.GetAudio())
		assert.Equal(t, "audio/mpeg", resp.GetMimeType())
		reqs := provider.requests()
		parts = append(parts, reqs[len(parts)].Text)
		assert.Greater(t, resp.GetNextOffset(), offset)
		offset = resp.GetNextOffset()
		done = resp.GetDone()
	}
	require.True(t, done, "following next_offset must reach done")
	require.GreaterOrEqual(t, len(parts), 2)
	require.Equal(t, len(parts), provider.callCount())
	assert.Equal(t, int32(len([]rune(spoken))), offset)

	for _, req := range provider.requests() {
		assert.NotContains(t, req.Text, secretCode, "code block content must never be sent")
		assert.LessOrEqual(t, len([]rune(req.Text)), maxChars)
		assert.NotEmpty(t, req.Text)
	}
	joinedParts := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	joinedSpoken := strings.Join(strings.Fields(spoken), " ")
	assert.Equal(t, joinedSpoken, joinedParts, "parts must cover the spoken text in order")
	assert.Contains(t, strings.Join(parts, "\n"), "Code is on screen.")

	rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
	require.Len(t, rows, len(parts), "one speech_usage row per provider request")
	for _, row := range rows {
		assert.Equal(t, sess.SessionID, row.SessionID)
		assert.Equal(t, def.ID, row.AgentDefinitionID)
		assert.Equal(t, testIssuer, row.PayerIss)
		assert.Equal(t, "alice", row.PayerSub)
		assert.Equal(t, session.TextToSpeech, row.Direction)
		assert.Equal(t, "test/tts-paginate", row.Model)
		require.NotNil(t, row.GenerationID)
		assert.Equal(t, "gen-speak-part", *row.GenerationID)
		assert.Nil(t, row.CostUSD)
		assert.Nil(t, row.UnknownCostFlaggedAt)
	}
}

func TestSpeakReply_EndedAndArchivedSessionsWork(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	aliceCtx := ctxAs(humanClaims("alice"))

	t.Run("ended session", func(t *testing.T) {
		sess := f.createSession(t, ctx, def, alice, session.StatusDone)
		reply := speakIntegrationAppendReply(t, ctx, f.store, sess.SessionID, "ended session reply")
		provider := &speakIntegrationProvider{}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/tts-ended"})

		resp, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.NoError(t, err)
		assert.NotEmpty(t, resp.GetAudio())
		assert.True(t, resp.GetDone())
		require.Equal(t, 1, provider.callCount())
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		assert.Equal(t, "test/tts-ended", rows[0].Model)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("archived session", func(t *testing.T) {
		client := speakStartArchiveMinIO(ctx, t)
		storeWithS3 := session.New(f.db.Pool, nil, session.WithS3(client))
		srv := handlers.NewSessionServer(ctx, storeWithS3, testIssuer, nil, "", nil, nil, nil)
		srv.SetSpeechStore(storeWithS3.Speech())
		provider := &speakIntegrationProvider{}
		srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/tts-archived"})

		sess := f.createSession(t, ctx, def, alice, session.StatusDone)
		reply := speakIntegrationAppendReply(t, ctx, storeWithS3, sess.SessionID, "archived reply text")
		speakUploadArchiveObject(t, ctx, client, sess.SessionID, []events.Event{reply})
		require.NoError(t, storeWithS3.Archive().Put(ctx, session.ArchiveIndex{
			SessionID:  sess.SessionID,
			S3Bucket:   speakArchiveTestBucket,
			S3Key:      speakArchiveObjectKey(sess.SessionID),
			EventCount: 1,
			MinSeq:     reply.Seq,
			MaxSeq:     reply.Seq,
		}))
		_, err := f.db.Pool.Exec(ctx, `DELETE FROM transcript_event WHERE session_id = $1`, sess.SessionID)
		require.NoError(t, err)

		resp, err := srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.NoError(t, err)
		assert.NotEmpty(t, resp.GetAudio())
		assert.True(t, resp.GetDone())
		require.Equal(t, 1, provider.callCount())
		expected, isReply, err := speechtext.Text(reply.Type, reply.Payload)
		require.NoError(t, err)
		require.True(t, isReply)
		assert.Equal(t, expected, provider.requests()[0].Text)

		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		assert.Equal(t, "test/tts-archived", rows[0].Model)
		assert.Equal(t, "alice", rows[0].PayerSub)
		assert.Nil(t, rows[0].CostUSD)
	})
}

func TestSpeakReply_ProviderOutcomes(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	aliceCtx := ctxAs(humanClaims("alice"))
	newSession := func(t *testing.T) (*session.Session, events.Event) {
		sess := f.createSession(t, ctx, def, alice, session.StatusRunning)
		reply := speakIntegrationAppendReply(t, ctx, f.store, sess.SessionID, "provider outcome reply")
		return sess, reply
	}

	t.Run("default config and restriction off", func(t *testing.T) {
		sess, reply := newSession(t)
		var gotBody map[string]any
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("X-Generation-Id", "gen-default-config")
			_, _ = w.Write([]byte("mp3-default"))
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{})

		resp, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.NoError(t, err)
		assert.NotEmpty(t, resp.GetAudio())
		assert.Equal(t, handlers.DefaultSpeechModel, gotBody["model"])
		_, hasVoice := gotBody["voice"]
		assert.False(t, hasVoice, "an empty configured voice must send no voice field")
		_, hasProvider := gotBody["provider"]
		assert.False(t, hasProvider, "provider restriction must be off by default")
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		assert.Equal(t, handlers.DefaultSpeechModel, rows[0].Model)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("4xx discards row", func(t *testing.T) {
		sess, reply := newSession(t)
		var hits int
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"bad speech request"}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{SpeechModel: "test/tts-4xx"})

		_, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.Equal(t, "speech synthesis provider unavailable", status.Convert(err).Message())
		assert.Equal(t, 1, hits)
		assert.Empty(t, speechIntegrationRows(t, ctx, f.db, sess.SessionID))
	})

	t.Run("5xx keeps one row with generation id", func(t *testing.T) {
		sess, reply := newSession(t)
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-tts-5xx")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"upstream exploded"}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{SpeechModel: "test/tts-5xx"})

		_, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.Equal(t, "speech synthesis provider unavailable", status.Convert(err).Message())
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].GenerationID)
		assert.Equal(t, "gen-tts-5xx", *rows[0].GenerationID)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("timeout keeps one row", func(t *testing.T) {
		sess, reply := newSession(t)
		provider := &speakIntegrationProvider{
			fn: func(context.Context, llm.SynthesisRequest) (llm.SynthesisResult, error) {
				return llm.SynthesisResult{}, context.DeadlineExceeded
			},
		}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/tts-timeout"})

		_, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.DeadlineExceeded, status.Code(err))
		assert.Equal(t, "speech synthesis timed out", status.Convert(err).Message())
		assert.Equal(t, 1, provider.callCount())
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		assert.Nil(t, rows[0].GenerationID)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("restriction sends zdr and no qualifying provider fails clearly", func(t *testing.T) {
		sess, reply := newSession(t)
		var hits int
		var gotBody map[string]any
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-nqp")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"No endpoints found matching your data policy","code":404}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{
			SpeechModel:       "test/restricted-tts",
			RestrictProviders: true,
		})

		_, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Equal(t, `no provider meeting the deployment's restriction serves the speech model "test/restricted-tts"`, status.Convert(err).Message())
		assert.Equal(t, 1, hits, "no fallback request may be made")
		providerBody, _ := gotBody["provider"].(map[string]any)
		assert.Equal(t, true, providerBody["zdr"])
		assert.Empty(t, speechIntegrationRows(t, ctx, f.db, sess.SessionID))
	})

	t.Run("caller disconnect mid-call still records one row", func(t *testing.T) {
		sess, reply := newSession(t)
		gen := "gen-tts-disconnect"
		entered := make(chan struct{})
		release := make(chan struct{})
		var providerCtxErr error
		provider := &speakIntegrationProvider{
			fn: func(providerCtx context.Context, _ llm.SynthesisRequest) (llm.SynthesisResult, error) {
				close(entered)
				<-release
				providerCtxErr = providerCtx.Err()
				return llm.SynthesisResult{Audio: []byte("mp3-disconnected"), MimeType: "audio/mpeg", GenerationID: &gen}, nil
			},
		}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/tts-disconnect"})

		callCtx, cancel := context.WithCancel(aliceCtx)
		defer cancel()
		type result struct {
			resp *pb.SpeakReplyResponse
			err  error
		}
		resultCh := make(chan result, 1)
		go func() {
			resp, err := f.srv.SpeakReply(callCtx, &pb.SpeakReplyRequest{
				SessionId: sess.SessionID.String(),
				EventId:   reply.EventID.String(),
			})
			resultCh <- result{resp: resp, err: err}
		}()

		<-entered
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		assert.Nil(t, rows[0].CostUSD, "row must be opened before the provider answers")
		cancel()
		close(release)

		res := <-resultCh
		require.NoError(t, res.err)
		assert.Equal(t, []byte("mp3-disconnected"), res.resp.GetAudio())
		assert.NoError(t, providerCtxErr, "provider call must survive caller cancellation")

		rows = speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].GenerationID)
		assert.Equal(t, gen, *rows[0].GenerationID)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("begin request failure does not call provider", func(t *testing.T) {
		sess := f.createSession(t, ctx, nil, alice, session.StatusRunning)
		reply := speakIntegrationAppendReply(t, ctx, f.store, sess.SessionID, "no agent assignment")
		provider := &speakIntegrationProvider{}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/tts"})

		_, err := f.srv.SpeakReply(aliceCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "record speech request")
		assert.Zero(t, provider.callCount())
		assert.Empty(t, speechIntegrationRows(t, ctx, f.db, sess.SessionID))
	})
}

func TestSpeakReply_NoAudioLeakInDatabaseLogsOrSpans(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	sess := f.createSession(t, ctx, def, alice, session.StatusRunning)
	replyMarker := "SPEAK-REPLY-SECRET-5521"
	reply := speakIntegrationAppendReply(t, ctx, f.store, sess.SessionID, "Reply text "+replyMarker+" end.")
	providerBodyMarker := "PROVIDER-BODY-SECRET-8812"

	audioMarker := "SPEAK-AUDIO-MARKER-9f2c4e1bZZZ"
	require.Zero(t, len(audioMarker)%3)
	b64Marker := base64.StdEncoding.EncodeToString([]byte(audioMarker))
	audio := append([]byte(audioMarker), 0x1a, 0x45, 0xdf, 0xa3, 0x00, 0x01, 0x02)
	require.True(t, strings.HasPrefix(base64.StdEncoding.EncodeToString(audio), b64Marker))

	logCapture := &transcribeSpeechLogCapture{}
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(logCapture))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		_ = tp.Shutdown(context.Background())
	})

	client := startTranscribeSpeechGRPC(t, f.srv,
		[]grpc.ServerOption{grpc.StatsHandler(otelgrpc.NewServerHandler())},
		[]grpc.DialOption{grpc.WithStatsHandler(otelgrpc.NewClientHandler())},
	)

	assertNoLeak := func(t *testing.T, dbMarkers, combinedMarkers []string) {
		t.Helper()
		logs := logCapture.String()
		require.NotEmpty(t, strings.TrimSpace(logs), "logs must be captured")
		spans := exporter.GetSpans()
		require.NotEmpty(t, spans, "spans must be captured")
		combined := logs + "\n" + transcribeSpeechSpansString(spans)
		for _, marker := range combinedMarkers {
			assert.NotContains(t, combined, marker)
		}
		assertSpeechMarkersAbsentFromDatabase(t, ctx, f.db, dbMarkers...)
	}

	t.Run("success", func(t *testing.T) {
		logCapture.Reset()
		exporter.Reset()
		var requestBody []byte
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestBody, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("X-Generation-Id", "gen-leak-ok")
			_, _ = w.Write(audio)
		}))
		defer providerSrv.Close()
		transport := otelhttp.NewTransport(providerSrv.Client().Transport)
		httpClient := &http.Client{Transport: transport}
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(httpClient)), handlers.SpeechConfig{SpeechModel: "test/leak-tts", Voice: "af_heart"})

		resp, err := client.SpeakReply(context.Background(), &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.NoError(t, err)
		assert.Equal(t, audio, resp.GetAudio())
		assert.Equal(t, "audio/mpeg", resp.GetMimeType())

		var body map[string]any
		require.NoError(t, json.Unmarshal(requestBody, &body))
		for key := range body {
			assert.Contains(t, []string{"model", "input", "voice", "response_format"}, key)
		}
		assert.Equal(t, "test/leak-tts", body["model"])
		assertNoLeak(t, []string{audioMarker, b64Marker}, []string{audioMarker, b64Marker, replyMarker})
	})

	t.Run("failure", func(t *testing.T) {
		logCapture.Reset()
		exporter.Reset()
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-leak-fail")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, fmt.Sprintf(`{"error":{"message":%q}}`, providerBodyMarker))
		}))
		defer providerSrv.Close()
		transport := otelhttp.NewTransport(providerSrv.Client().Transport)
		httpClient := &http.Client{Transport: transport}
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(httpClient)), handlers.SpeechConfig{SpeechModel: "test/leak-tts", Voice: "af_heart"})

		_, err := client.SpeakReply(context.Background(), &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.NotContains(t, status.Convert(err).Message(), providerBodyMarker)
		assertNoLeak(t, []string{audioMarker, b64Marker}, []string{audioMarker, b64Marker, replyMarker, providerBodyMarker})
	})

	t.Run("timeout", func(t *testing.T) {
		logCapture.Reset()
		exporter.Reset()
		provider := &speakIntegrationProvider{
			fn: func(context.Context, llm.SynthesisRequest) (llm.SynthesisResult, error) {
				return llm.SynthesisResult{}, context.DeadlineExceeded
			},
		}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{SpeechModel: "test/leak-tts", Voice: "af_heart"})

		_, err := client.SpeakReply(context.Background(), &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   reply.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.DeadlineExceeded, status.Code(err))
		assertNoLeak(t, []string{audioMarker, b64Marker}, []string{audioMarker, b64Marker, replyMarker})
	})
}

const (
	speakArchiveTestMinioUser = "minioadmin"
	speakArchiveTestMinioPass = "minioadmin"
	speakArchiveTestBucket    = "whagent-speak-archive-test"
)

func speakStartArchiveMinIO(ctx context.Context, t *testing.T) *s3.Client {
	t.Helper()
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "cgr.dev/chainguard/minio:latest@sha256:bd014394a80898e68c149f2311fdf8d5a2c2f3bb2c33b9327ae6d02b4b065ae1",
			ExposedPorts: []string{"9000/tcp"},
			Env: map[string]string{
				"MINIO_ROOT_USER":     speakArchiveTestMinioUser,
				"MINIO_ROOT_PASSWORD": speakArchiveTestMinioPass,
			},
			Cmd:        []string{"server", "/data"},
			WaitingFor: wait.ForHTTP("/minio/health/live").WithPort("9000/tcp").WithStartupTimeout(60 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err, "start minio container")
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })

	host, err := ctr.Host(ctx)
	require.NoError(t, err, "minio host")
	port, err := ctr.MappedPort(ctx, "9000/tcp")
	require.NoError(t, err, "minio port")
	endpoint := fmt.Sprintf("http://%s:%s", host, port.Port())

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: speakArchiveTestMinioUser, SecretAccessKey: speakArchiveTestMinioPass}, nil
		})),
	)
	require.NoError(t, err, "load aws config")
	raw := awss3.NewFromConfig(awsCfg, func(o *awss3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})
	deadline := time.Now().Add(60 * time.Second)
	for {
		_, err = raw.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String(speakArchiveTestBucket)})
		var owned *s3types.BucketAlreadyOwnedByYou
		if err == nil || errors.As(err, &owned) {
			break
		}
		require.True(t, time.Now().Before(deadline), "create test bucket: %v", err)
		time.Sleep(500 * time.Millisecond)
	}

	client, err := s3.NewClient(ctx, s3.Config{
		Bucket:    speakArchiveTestBucket,
		Region:    "us-east-1",
		Endpoint:  endpoint,
		AccessKey: speakArchiveTestMinioUser,
		SecretKey: speakArchiveTestMinioPass,
	})
	require.NoError(t, err, "s3.NewClient")
	return client
}

func speakArchiveObjectKey(sessionID uuid.UUID) string {
	return fmt.Sprintf("sessions/%s.jsonl.gz", sessionID)
}

func speakUploadArchiveObject(t *testing.T, ctx context.Context, client *s3.Client, sessionID uuid.UUID, evs []events.Event) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	for _, ev := range evs {
		line, err := json.Marshal(ev)
		require.NoError(t, err)
		_, err = gz.Write(line)
		require.NoError(t, err)
		_, err = gz.Write([]byte("\n"))
		require.NoError(t, err)
	}
	require.NoError(t, gz.Close())

	_, err := client.Upload(ctx, speakArchiveObjectKey(sessionID), buf.Bytes(), &s3.UploadOptions{ContentType: "application/gzip"})
	require.NoError(t, err, "upload fixture archive object")
}
