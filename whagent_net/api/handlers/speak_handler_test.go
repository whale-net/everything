package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/speechtext"
)

const speakUnitIssuer = "https://speak-unit.example.test"

type speakUnitSessions struct {
	session.SessionStore
	mu   sync.Mutex
	byID map[uuid.UUID]*session.Session
}

func newSpeakUnitSessions(sessions ...*session.Session) *speakUnitSessions {
	f := &speakUnitSessions{byID: map[uuid.UUID]*session.Session{}}
	for _, s := range sessions {
		if s != nil {
			f.byID[s.SessionID] = s
		}
	}
	return f
}

func (f *speakUnitSessions) GetByID(_ context.Context, id uuid.UUID) (*session.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byID[id], nil
}

type speakUnitTranscript struct {
	session.TranscriptStore
	mu     sync.Mutex
	events map[uuid.UUID]map[uuid.UUID]events.Event
}

func newSpeakUnitTranscript() *speakUnitTranscript {
	return &speakUnitTranscript{events: map[uuid.UUID]map[uuid.UUID]events.Event{}}
}

func (f *speakUnitTranscript) add(sessionID uuid.UUID, eventType string, payload any) events.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	ev := events.Event{
		EventID:     uuid.New(),
		SessionID:   sessionID,
		Type:        eventType,
		Payload:     raw,
		CommittedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if f.events[sessionID] == nil {
		f.events[sessionID] = map[uuid.UUID]events.Event{}
	}
	f.events[sessionID][ev.EventID] = ev
	return ev
}

func (f *speakUnitTranscript) ReadByIDs(_ context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]events.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []events.Event
	for _, id := range ids {
		if ev, ok := f.events[sessionID][id]; ok {
			out = append(out, ev)
		}
	}
	return out, nil
}

type speakUnitStore struct {
	sessionStore
	sessions   *speakUnitSessions
	transcript *speakUnitTranscript
}

func (s *speakUnitStore) Sessions() session.SessionStore      { return s.sessions }
func (s *speakUnitStore) Transcript() session.TranscriptStore { return s.transcript }

type speakUnitRow struct {
	sessionID    uuid.UUID
	payer        session.Subject
	direction    session.SpeechDirection
	model        string
	generationID *string
	costUSD      *float64
	settled      bool
}

type speakUnitUsageStore struct {
	session.SpeechUsageStore

	mu                    sync.Mutex
	rows                  map[uuid.UUID]*speakUnitRow
	beginCalls            int
	settleCalls           int
	discardCalls          int
	beginErr              error
	lastSettleCtxErr      error
	lastSettleHasDeadline bool
}

func newSpeakUnitUsageStore() *speakUnitUsageStore {
	return &speakUnitUsageStore{rows: map[uuid.UUID]*speakUnitRow{}}
}

func (f *speakUnitUsageStore) BeginRequest(_ context.Context, sessionID uuid.UUID, payer session.Subject, direction session.SpeechDirection, model string) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginCalls++
	if f.beginErr != nil {
		return uuid.Nil, f.beginErr
	}
	id := uuid.New()
	f.rows[id] = &speakUnitRow{
		sessionID: sessionID,
		payer:     payer,
		direction: direction,
		model:     model,
	}
	return id, nil
}

func (f *speakUnitUsageStore) SettleRequest(ctx context.Context, id uuid.UUID, generationID *string, costUSD *float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settleCalls++
	f.lastSettleCtxErr = ctx.Err()
	_, f.lastSettleHasDeadline = ctx.Deadline()
	row, ok := f.rows[id]
	if !ok {
		return errors.New("row not found")
	}
	row.generationID = generationID
	row.costUSD = costUSD
	row.settled = true
	return nil
}

func (f *speakUnitUsageStore) DiscardRequest(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discardCalls++
	if _, ok := f.rows[id]; !ok {
		return errors.New("row not found")
	}
	delete(f.rows, id)
	return nil
}

func (f *speakUnitUsageStore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rows)
}

func (f *speakUnitUsageStore) onlyRow(t *testing.T) *speakUnitRow {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.rows, 1)
	for _, row := range f.rows {
		return row
	}
	return nil
}

type speakUnitProvider struct {
	mu             sync.Mutex
	synthCalls     int
	transcribeHits int
	reqs           []llm.SynthesisRequest
	fn             func(context.Context, llm.SynthesisRequest) (llm.SynthesisResult, error)
}

func (p *speakUnitProvider) Transcribe(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
	p.mu.Lock()
	p.transcribeHits++
	p.mu.Unlock()
	return llm.TranscriptionResult{}, errors.New("transcription not stubbed")
}

func (p *speakUnitProvider) Synthesize(ctx context.Context, req llm.SynthesisRequest) (llm.SynthesisResult, error) {
	p.mu.Lock()
	p.synthCalls++
	p.reqs = append(p.reqs, req)
	fn := p.fn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	gen := "gen-speak-unit"
	return llm.SynthesisResult{
		Audio:        []byte("mp3-audio-" + req.Text),
		MimeType:     "audio/mpeg",
		GenerationID: &gen,
	}, nil
}

func (p *speakUnitProvider) synthesisCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.synthCalls
}

func (p *speakUnitProvider) synthesisRequests() []llm.SynthesisRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]llm.SynthesisRequest, len(p.reqs))
	copy(out, p.reqs)
	return out
}

func speakUnitSubject(sub string) session.Subject {
	return session.Subject{Iss: speakUnitIssuer, Sub: sub, Kind: session.SubjectKindHuman}
}

func speakUnitCallerCtx(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Subject:  sub,
		ClientID: "whagent-net-ui",
	})
}

func newSpeakUnitServer(sessions *speakUnitSessions, transcript *speakUnitTranscript, provider SpeechClient, speechStore session.SpeechUsageStore, cfg SpeechConfig) *SessionServer {
	return &SessionServer{
		store: &speakUnitStore{
			sessions:   sessions,
			transcript: transcript,
		},
		issuer:       speakUnitIssuer,
		speechClient: provider,
		speechStore:  speechStore,
		speechConfig: cfg,
	}
}

func TestSpeakReply_AuthorizationParityWithReadTranscript(t *testing.T) {
	alice := speakUnitSubject("alice")
	bob := speakUnitSubject("bob")
	runningAlice := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	privateBob := &session.Session{
		SessionID:       uuid.New(),
		Subject:         bob,
		OnBehalfOf:      bob,
		Status:          session.StatusRunning,
		PrivateSessions: true,
	}

	cases := []struct {
		name      string
		ctx       context.Context
		sess      *session.Session
		sessionID string
		useClaims bool
		wantCode  codes.Code
	}{
		{"missing identity", context.Background(), runningAlice, runningAlice.SessionID.String(), true, codes.Unauthenticated},
		{"unknown session", speakUnitCallerCtx("alice"), nil, uuid.NewString(), false, codes.NotFound},
		{"malformed session id", speakUnitCallerCtx("alice"), runningAlice, "not-a-uuid", false, codes.InvalidArgument},
		{"private session caller cannot read", speakUnitCallerCtx("alice"), privateBob, privateBob.SessionID.String(), false, codes.NotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transcript := newSpeakUnitTranscript()
			eventID := uuid.NewString()
			if tc.sess != nil {
				ev := transcript.add(tc.sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
					"role":    "assistant",
					"content": "stored reply",
				})
				eventID = ev.EventID.String()
			}
			provider := &speakUnitProvider{}
			usageStore := newSpeakUnitUsageStore()
			srv := newSpeakUnitServer(newSpeakUnitSessions(tc.sess), transcript, provider, usageStore, SpeechConfig{})

			callRead := func(ctx context.Context) error {
				_, err := srv.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: tc.sessionID})
				return err
			}
			callSpeak := func(ctx context.Context) error {
				_, err := srv.SpeakReply(ctx, &pb.SpeakReplyRequest{
					SessionId: tc.sessionID,
					EventId:   eventID,
				})
				return err
			}
			if tc.useClaims {
				callReadThroughClaims := func(ctx context.Context) error {
					_, err := RequireClaimsUnaryInterceptor(ctx, &pb.ReadTranscriptRequest{}, &grpc.UnaryServerInfo{FullMethod: "/whagent.v1.SessionService/ReadTranscript"}, func(ctx context.Context, _ interface{}) (interface{}, error) {
						return srv.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: tc.sessionID})
					})
					return err
				}
				callSpeakThroughClaims := func(ctx context.Context) error {
					_, err := RequireClaimsUnaryInterceptor(ctx, &pb.SpeakReplyRequest{}, &grpc.UnaryServerInfo{FullMethod: "/whagent.v1.SessionService/SpeakReply"}, func(ctx context.Context, _ interface{}) (interface{}, error) {
						return srv.SpeakReply(ctx, &pb.SpeakReplyRequest{SessionId: tc.sessionID, EventId: eventID})
					})
					return err
				}
				callRead = callReadThroughClaims
				callSpeak = callSpeakThroughClaims
			}

			readErr := callRead(tc.ctx)
			speakErr := callSpeak(tc.ctx)

			require.Error(t, readErr)
			require.Error(t, speakErr)
			assert.Equal(t, tc.wantCode, status.Code(speakErr))
			assert.Equal(t, status.Code(readErr), status.Code(speakErr))
			assert.Equal(t, status.Convert(readErr).Message(), status.Convert(speakErr).Message())
			assert.Zero(t, provider.synthesisCalls(), "no provider request may be made")
			assert.Zero(t, usageStore.beginCalls, "no speech_usage row may be opened")
			assert.Zero(t, usageStore.count(), "no speech_usage rows may exist")
		})
	}
}

func TestSpeakReply_RejectsNonReplyTargetsAndBadInput(t *testing.T) {
	alice := speakUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	transcript := newSpeakUnitTranscript()
	userEvent := transcript.add(sess.SessionID, events.EventTypeUserMessage, map[string]any{
		"role":    "user",
		"content": "hello",
	})
	toolEvent := transcript.add(sess.SessionID, events.EventTypeToolResult+":0", map[string]any{
		"content": "tool output",
	})
	toolOnlyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
		"role":       "assistant",
		"tool_calls": []map[string]any{{"id": "1", "name": "search"}},
	})
	replyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
		"role":    "assistant",
		"content": "hello world",
	})
	otherSession := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	otherReply := transcript.add(otherSession.SessionID, events.EventTypeAssistantMessage, map[string]any{
		"role":    "assistant",
		"content": "other session reply",
	})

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
			provider := &speakUnitProvider{}
			usageStore := newSpeakUnitUsageStore()
			srv := newSpeakUnitServer(newSpeakUnitSessions(sess, otherSession), transcript, provider, usageStore, SpeechConfig{})

			resp, err := srv.SpeakReply(speakUnitCallerCtx("alice"), &pb.SpeakReplyRequest{
				SessionId: sess.SessionID.String(),
				EventId:   tc.eventID,
				Offset:    tc.offset,
			})
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, tc.wantCode, status.Code(err))
			assert.Zero(t, provider.synthesisCalls())
			assert.Zero(t, usageStore.beginCalls)
			assert.Zero(t, usageStore.count())
		})
	}
}

func TestSpeakReply_SuccessRecordsPayerAndForwardsConfig(t *testing.T) {
	alice := speakUnitSubject("alice")
	bob := speakUnitSubject("bob")
	gen := "gen-speak-42"

	cases := []struct {
		name         string
		sessStatus   session.Status
		caller       string
		cfg          SpeechConfig
		wantPayer    session.Subject
		wantModel    string
		wantVoice    string
		wantRestrict bool
	}{
		{
			name:       "defaults with non-owner reader on running session",
			sessStatus: session.StatusRunning,
			caller:     "bob",
			cfg:        SpeechConfig{},
			wantPayer:  bob,
			wantModel:  DefaultSpeechModel,
			wantVoice:  "",
		},
		{
			name:         "overrides and ended session owned by caller",
			sessStatus:   session.StatusDone,
			caller:       "alice",
			cfg:          SpeechConfig{SpeechModel: "test/tts-override", Voice: "custom_voice", RestrictProviders: true, MaxChars: 120},
			wantPayer:    alice,
			wantModel:    "test/tts-override",
			wantVoice:    "custom_voice",
			wantRestrict: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := &session.Session{
				SessionID:  uuid.New(),
				Subject:    alice,
				OnBehalfOf: alice,
				Status:     tc.sessStatus,
			}
			transcript := newSpeakUnitTranscript()
			replyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
				"role":    "assistant",
				"content": "Hello there.",
			})
			provider := &speakUnitProvider{
				fn: func(context.Context, llm.SynthesisRequest) (llm.SynthesisResult, error) {
					return llm.SynthesisResult{
						Audio:        []byte("mp3-payload"),
						MimeType:     "audio/mpeg",
						GenerationID: &gen,
					}, nil
				},
			}
			usageStore := newSpeakUnitUsageStore()
			srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, provider, usageStore, tc.cfg)

			resp, err := srv.SpeakReply(speakUnitCallerCtx(tc.caller), &pb.SpeakReplyRequest{
				SessionId: sess.SessionID.String(),
				EventId:   replyEvent.EventID.String(),
			})
			require.NoError(t, err)

			spoken, isReply, err := speechtext.Text(replyEvent.Type, replyEvent.Payload)
			require.NoError(t, err)
			require.True(t, isReply)

			assert.Equal(t, []byte("mp3-payload"), resp.GetAudio())
			assert.Equal(t, "audio/mpeg", resp.GetMimeType())
			assert.True(t, resp.GetDone())
			assert.Equal(t, int32(len([]rune(spoken))), resp.GetNextOffset())

			require.Equal(t, 1, provider.synthesisCalls())
			req := provider.synthesisRequests()[0]
			assert.Equal(t, tc.wantModel, req.Model)
			assert.Equal(t, tc.wantVoice, req.Voice)
			assert.Equal(t, tc.wantRestrict, req.RestrictProviders)
			assert.Equal(t, spoken, req.Text)

			assert.Equal(t, 1, usageStore.beginCalls)
			assert.Equal(t, 1, usageStore.settleCalls)
			assert.Zero(t, usageStore.discardCalls)
			assert.Equal(t, 1, usageStore.count())
			row := usageStore.onlyRow(t)
			assert.Equal(t, sess.SessionID, row.sessionID)
			assert.Equal(t, tc.wantPayer, row.payer)
			assert.Equal(t, session.TextToSpeech, row.direction)
			assert.Equal(t, tc.wantModel, row.model)
			assert.True(t, row.settled)
			require.NotNil(t, row.generationID)
			assert.Equal(t, gen, *row.generationID)
			assert.Nil(t, row.costUSD)
		})
	}
}

func TestSpeakReply_FollowsNextOffsetOnePartPerRequest(t *testing.T) {
	alice := speakUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	secretCode := "secretCodeToken"
	content := strings.Repeat("First paragraph with enough words to be split across several spoken parts. ", 3) +
		"\n\n```go\nfunc " + secretCode + "() { panic(\"never read\") }\n```\n\n" +
		strings.Repeat("Second paragraph after the code block that also keeps going with more words. ", 3)
	transcript := newSpeakUnitTranscript()
	replyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
		"role":    "assistant",
		"content": content,
	})
	spoken, isReply, err := speechtext.Text(replyEvent.Type, replyEvent.Payload)
	require.NoError(t, err)
	require.True(t, isReply)
	require.Contains(t, spoken, "Code is on screen.")
	require.NotContains(t, spoken, secretCode)

	const maxChars = 120
	provider := &speakUnitProvider{
		fn: func(_ context.Context, req llm.SynthesisRequest) (llm.SynthesisResult, error) {
			require.LessOrEqual(t, len([]rune(req.Text)), maxChars)
			require.NotEmpty(t, req.Text)
			gen := "gen-part"
			return llm.SynthesisResult{
				Audio:        []byte("mp3-part"),
				MimeType:     "audio/mpeg",
				GenerationID: &gen,
			}, nil
		},
	}
	usageStore := newSpeakUnitUsageStore()
	srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, provider, usageStore, SpeechConfig{MaxChars: maxChars})
	callerCtx := speakUnitCallerCtx("alice")

	var parts []string
	var audios [][]byte
	offset := int32(0)
	done := false
	for i := 0; i < 100 && !done; i++ {
		resp, err := srv.SpeakReply(callerCtx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   replyEvent.EventID.String(),
			Offset:    offset,
		})
		require.NoError(t, err)
		require.NotEmpty(t, resp.GetAudio())
		assert.Equal(t, "audio/mpeg", resp.GetMimeType())
		audios = append(audios, resp.GetAudio())
		parts = append(parts, provider.synthesisRequests()[len(parts)].Text)
		assert.Greater(t, resp.GetNextOffset(), offset, "offset must advance")
		offset = resp.GetNextOffset()
		done = resp.GetDone()
	}
	require.True(t, done, "following next_offset must reach done")
	require.GreaterOrEqual(t, len(parts), 2)
	require.Equal(t, len(parts), provider.synthesisCalls())
	require.Equal(t, len(parts), usageStore.count())
	assert.Equal(t, len(parts), usageStore.beginCalls)
	assert.Equal(t, len(parts), usageStore.settleCalls)
	assert.Zero(t, usageStore.discardCalls)
	assert.Len(t, audios, len(parts))

	for _, req := range provider.synthesisRequests() {
		assert.NotContains(t, req.Text, secretCode, "code block content must never be sent")
		assert.LessOrEqual(t, len([]rune(req.Text)), maxChars)
		assert.NotEmpty(t, req.Text)
	}
	joinedParts := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	joinedSpoken := strings.Join(strings.Fields(spoken), " ")
	assert.Equal(t, joinedSpoken, joinedParts, "parts must cover the spoken text in order")
	assert.Contains(t, strings.Join(parts, "\n"), "Code is on screen.")
	assert.Equal(t, int32(len([]rune(spoken))), offset)

	usageStore.mu.Lock()
	defer usageStore.mu.Unlock()
	for _, row := range usageStore.rows {
		assert.Equal(t, session.TextToSpeech, row.direction)
		assert.Equal(t, DefaultSpeechModel, row.model)
		assert.True(t, row.settled)
		assert.Nil(t, row.costUSD)
	}
}

func TestSpeakReply_ProviderErrorMapping(t *testing.T) {
	alice := speakUnitSubject("alice")
	restrictedModel := "test/restricted-tts"
	cases := []struct {
		name         string
		cfg          SpeechConfig
		providerErr  error
		wantCode     codes.Code
		wantMsg      string
		wantRows     int
		wantSettle   int
		wantDiscards int
	}{
		{
			name:        "timeout keeps one row",
			providerErr: context.DeadlineExceeded,
			wantCode:    codes.DeadlineExceeded,
			wantMsg:     "speech synthesis timed out",
			wantRows:    1,
			wantSettle:  1,
		},
		{
			name:        "generic provider failure keeps one row",
			providerErr: errors.New("provider failure"),
			wantCode:    codes.Unavailable,
			wantMsg:     "speech synthesis provider unavailable",
			wantRows:    1,
			wantSettle:  1,
		},
		{
			name:         "no qualifying provider fails precondition and discards",
			cfg:          SpeechConfig{SpeechModel: restrictedModel, RestrictProviders: true},
			providerErr:  &llm.SpeechError{NotCharged: true, NoQualifyingProvider: true},
			wantCode:     codes.FailedPrecondition,
			wantMsg:      fmt.Sprintf("no provider meeting the deployment's restriction serves the speech model %q", restrictedModel),
			wantRows:     0,
			wantDiscards: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := &session.Session{
				SessionID:  uuid.New(),
				Subject:    alice,
				OnBehalfOf: alice,
				Status:     session.StatusRunning,
			}
			transcript := newSpeakUnitTranscript()
			replyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
				"role":    "assistant",
				"content": "speak this reply SECRET-REPLY-9911",
			})
			provider := &speakUnitProvider{
				fn: func(context.Context, llm.SynthesisRequest) (llm.SynthesisResult, error) {
					return llm.SynthesisResult{}, tc.providerErr
				},
			}
			usageStore := newSpeakUnitUsageStore()
			srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, provider, usageStore, tc.cfg)

			resp, err := srv.SpeakReply(speakUnitCallerCtx("alice"), &pb.SpeakReplyRequest{
				SessionId: sess.SessionID.String(),
				EventId:   replyEvent.EventID.String(),
			})
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, tc.wantCode, status.Code(err))
			assert.Equal(t, tc.wantMsg, status.Convert(err).Message())
			assert.NotContains(t, status.Convert(err).Message(), "SECRET-REPLY-9911")
			assert.Equal(t, 1, provider.synthesisCalls())
			assert.Equal(t, 1, usageStore.beginCalls)
			assert.Equal(t, tc.wantSettle, usageStore.settleCalls)
			assert.Equal(t, tc.wantDiscards, usageStore.discardCalls)
			assert.Equal(t, tc.wantRows, usageStore.count())
			if tc.wantRows == 1 {
				row := usageStore.onlyRow(t)
				assert.True(t, row.settled)
				assert.Nil(t, row.costUSD)
			}
		})
	}
}

func TestSpeakReply_BeginRequestFailureAndMissingDependencies(t *testing.T) {
	alice := speakUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	transcript := newSpeakUnitTranscript()
	replyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
		"role":    "assistant",
		"content": "hello",
	})

	t.Run("begin request failure does not call provider", func(t *testing.T) {
		provider := &speakUnitProvider{}
		usageStore := newSpeakUnitUsageStore()
		usageStore.beginErr = errors.New("no open agent assignment")
		srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, provider, usageStore, SpeechConfig{})

		_, err := srv.SpeakReply(speakUnitCallerCtx("alice"), &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   replyEvent.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "record speech request")
		assert.Zero(t, provider.synthesisCalls())
		assert.Zero(t, usageStore.count())
		assert.Zero(t, usageStore.settleCalls)
		assert.Zero(t, usageStore.discardCalls)
	})

	t.Run("missing speech client", func(t *testing.T) {
		usageStore := newSpeakUnitUsageStore()
		srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, nil, usageStore, SpeechConfig{})
		_, err := srv.SpeakReply(speakUnitCallerCtx("alice"), &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   replyEvent.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.Equal(t, "speech synthesis is not configured", status.Convert(err).Message())
		assert.Zero(t, usageStore.beginCalls)
	})

	t.Run("missing speech store", func(t *testing.T) {
		provider := &speakUnitProvider{}
		srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, provider, nil, SpeechConfig{})
		_, err := srv.SpeakReply(speakUnitCallerCtx("alice"), &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   replyEvent.EventID.String(),
		})
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
		assert.Equal(t, "speech usage store is not configured", status.Convert(err).Message())
		assert.Zero(t, provider.synthesisCalls())
	})
}

func TestSpeakReply_CallerCancelStillSettlesRow(t *testing.T) {
	alice := speakUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	transcript := newSpeakUnitTranscript()
	replyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
		"role":    "assistant",
		"content": "disconnected still spoken",
	})
	gen := "gen-detached"
	entered := make(chan struct{})
	release := make(chan struct{})
	var providerCtxErr error
	var providerHasDeadline bool
	var providerRemaining time.Duration
	provider := &speakUnitProvider{
		fn: func(ctx context.Context, _ llm.SynthesisRequest) (llm.SynthesisResult, error) {
			close(entered)
			<-release
			providerCtxErr = ctx.Err()
			deadline, ok := ctx.Deadline()
			providerHasDeadline = ok
			if ok {
				providerRemaining = time.Until(deadline)
			}
			return llm.SynthesisResult{Audio: []byte("mp3"), MimeType: "audio/mpeg", GenerationID: &gen}, nil
		},
	}
	usageStore := newSpeakUnitUsageStore()
	srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, provider, usageStore, SpeechConfig{})

	ctx, cancel := context.WithCancel(speakUnitCallerCtx("alice"))
	defer cancel()
	type result struct {
		resp *pb.SpeakReplyResponse
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		resp, err := srv.SpeakReply(ctx, &pb.SpeakReplyRequest{
			SessionId: sess.SessionID.String(),
			EventId:   replyEvent.EventID.String(),
		})
		resultCh <- result{resp: resp, err: err}
	}()

	<-entered
	cancel()
	close(release)
	res := <-resultCh

	require.NoError(t, res.err)
	assert.Equal(t, []byte("mp3"), res.resp.GetAudio())
	assert.NoError(t, providerCtxErr, "provider call must be detached from caller cancellation")
	assert.True(t, providerHasDeadline, "provider call must carry its own timeout")
	assert.Greater(t, providerRemaining, 50*time.Second)
	assert.LessOrEqual(t, providerRemaining, 60*time.Second)

	assert.Equal(t, 1, usageStore.settleCalls)
	assert.Zero(t, usageStore.discardCalls)
	assert.Equal(t, 1, usageStore.count())
	row := usageStore.onlyRow(t)
	require.NotNil(t, row.generationID)
	assert.Equal(t, gen, *row.generationID)
	assert.Nil(t, row.costUSD)

	usageStore.mu.Lock()
	settleCtxErr := usageStore.lastSettleCtxErr
	settleHasDeadline := usageStore.lastSettleHasDeadline
	usageStore.mu.Unlock()
	assert.NoError(t, settleCtxErr, "row update must be detached from caller cancellation")
	assert.True(t, settleHasDeadline, "row update must carry its own timeout")
}

func TestSpeakReply_LogsCarryNoReplyTextOrAudio(t *testing.T) {
	alice := speakUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	transcript := newSpeakUnitTranscript()
	replyMarker := "SPEAK-REPLY-SECRET-5521"
	replyEvent := transcript.add(sess.SessionID, events.EventTypeAssistantMessage, map[string]any{
		"role":    "assistant",
		"content": replyMarker,
	})
	audioMarker := "SPEAK-AUDIO-SECRET-9f2c"
	provider := &speakUnitProvider{
		fn: func(context.Context, llm.SynthesisRequest) (llm.SynthesisResult, error) {
			return llm.SynthesisResult{Audio: []byte(audioMarker), MimeType: "audio/mpeg"}, errors.New("provider failed")
		},
	}
	usageStore := newSpeakUnitUsageStore()
	srv := newSpeakUnitServer(newSpeakUnitSessions(sess), transcript, provider, usageStore, SpeechConfig{})

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	_, err := srv.SpeakReply(speakUnitCallerCtx("alice"), &pb.SpeakReplyRequest{
		SessionId: sess.SessionID.String(),
		EventId:   replyEvent.EventID.String(),
	})
	require.Error(t, err)
	assert.NotContains(t, status.Convert(err).Message(), replyMarker)
	assert.NotContains(t, status.Convert(err).Message(), audioMarker)
	assert.Contains(t, logs.String(), "speech synthesis failed")
	assert.NotContains(t, logs.String(), replyMarker)
	assert.NotContains(t, logs.String(), audioMarker)
}
