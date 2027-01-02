package handlers

import (
	"bytes"
	"context"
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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

const transcribeSpeechUnitIssuer = "https://speech-unit.example.test"

type transcribeSpeechUnitSessions struct {
	session.SessionStore
	sess *session.Session
}

func (f transcribeSpeechUnitSessions) GetByID(context.Context, uuid.UUID) (*session.Session, error) {
	return f.sess, nil
}

type transcribeSpeechUnitStore struct {
	sessionStore
	sessions transcribeSpeechUnitSessions
}

func (f transcribeSpeechUnitStore) Sessions() session.SessionStore { return f.sessions }

type transcribeSpeechUnitRow struct {
	sessionID    uuid.UUID
	payer        session.Subject
	direction    session.SpeechDirection
	model        string
	generationID *string
	costUSD      *float64
	settled      bool
}

type transcribeSpeechUnitUsageStore struct {
	session.SpeechUsageStore

	mu                    sync.Mutex
	rows                  map[uuid.UUID]*transcribeSpeechUnitRow
	beginCalls            int
	settleCalls           int
	discardCalls          int
	beginErr              error
	lastSettleCtxErr      error
	lastSettleHasDeadline bool
}

func newTranscribeSpeechUnitUsageStore() *transcribeSpeechUnitUsageStore {
	return &transcribeSpeechUnitUsageStore{rows: map[uuid.UUID]*transcribeSpeechUnitRow{}}
}

func (f *transcribeSpeechUnitUsageStore) BeginRequest(_ context.Context, sessionID uuid.UUID, payer session.Subject, direction session.SpeechDirection, model string) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginCalls++
	if f.beginErr != nil {
		return uuid.Nil, f.beginErr
	}
	id := uuid.New()
	f.rows[id] = &transcribeSpeechUnitRow{
		sessionID: sessionID,
		payer:     payer,
		direction: direction,
		model:     model,
	}
	return id, nil
}

func (f *transcribeSpeechUnitUsageStore) SettleRequest(ctx context.Context, id uuid.UUID, generationID *string, costUSD *float64) error {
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

func (f *transcribeSpeechUnitUsageStore) DiscardRequest(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discardCalls++
	if _, ok := f.rows[id]; !ok {
		return errors.New("row not found")
	}
	delete(f.rows, id)
	return nil
}

func (f *transcribeSpeechUnitUsageStore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rows)
}

func (f *transcribeSpeechUnitUsageStore) onlyRow(t *testing.T) *transcribeSpeechUnitRow {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.rows, 1)
	for _, row := range f.rows {
		return row
	}
	return nil
}

type transcribeSpeechUnitProvider struct {
	mu      sync.Mutex
	calls   int
	lastReq llm.TranscriptionRequest
	fn      func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error)
}

func (p *transcribeSpeechUnitProvider) Transcribe(ctx context.Context, req llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
	p.mu.Lock()
	p.calls++
	p.lastReq = req
	fn := p.fn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return llm.TranscriptionResult{Text: "ok"}, nil
}

func (p *transcribeSpeechUnitProvider) Synthesize(ctx context.Context, req llm.SynthesisRequest) (llm.SynthesisResult, error) {
	return llm.SynthesisResult{}, errors.New("synthesis not stubbed")
}

func (p *transcribeSpeechUnitProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *transcribeSpeechUnitProvider) lastRequest() llm.TranscriptionRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastReq
}

func transcribeSpeechUnitSubject(sub string) session.Subject {
	return session.Subject{Iss: transcribeSpeechUnitIssuer, Sub: sub, Kind: session.SubjectKindHuman}
}

func transcribeSpeechUnitCallerCtx(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Subject:  sub,
		ClientID: "whagent-net-ui",
	})
}

func newTranscribeSpeechUnitServer(sess *session.Session, provider SpeechClient, speechStore session.SpeechUsageStore, cfg SpeechConfig) *SessionServer {
	return &SessionServer{
		store:        transcribeSpeechUnitStore{sessions: transcribeSpeechUnitSessions{sess: sess}},
		issuer:       transcribeSpeechUnitIssuer,
		speechClient: provider,
		speechStore:  speechStore,
		speechConfig: cfg,
	}
}

func TestTranscribeSpeech_AuthorizationParityWithSendTurn(t *testing.T) {
	alice := transcribeSpeechUnitSubject("alice")
	bob := transcribeSpeechUnitSubject("bob")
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
	publicBob := &session.Session{
		SessionID:  uuid.New(),
		Subject:    bob,
		OnBehalfOf: bob,
		Status:     session.StatusRunning,
	}

	type testCase struct {
		name      string
		ctx       context.Context
		sess      *session.Session
		sessionID string
		wantCode  codes.Code
	}
	cases := []testCase{
		{"missing identity", context.Background(), runningAlice, runningAlice.SessionID.String(), codes.Unauthenticated},
		{"unknown session", transcribeSpeechUnitCallerCtx("alice"), nil, uuid.NewString(), codes.NotFound},
		{"private session caller cannot read", transcribeSpeechUnitCallerCtx("alice"), privateBob, privateBob.SessionID.String(), codes.NotFound},
		{"readable session caller may not control", transcribeSpeechUnitCallerCtx("alice"), publicBob, publicBob.SessionID.String(), codes.PermissionDenied},
	}
	for _, status := range []session.Status{
		session.StatusDone,
		session.StatusStopped,
		session.StatusFailed,
		session.StatusCapped,
		session.StatusExpired,
	} {
		sess := &session.Session{
			SessionID:  uuid.New(),
			Subject:    alice,
			OnBehalfOf: alice,
			Status:     status,
		}
		cases = append(cases, testCase{
			"terminal " + string(status),
			transcribeSpeechUnitCallerCtx("alice"),
			sess,
			sess.SessionID.String(),
			codes.FailedPrecondition,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &transcribeSpeechUnitProvider{}
			usageStore := newTranscribeSpeechUnitUsageStore()
			srv := newTranscribeSpeechUnitServer(tc.sess, provider, usageStore, SpeechConfig{})

			_, speechErr := srv.TranscribeSpeech(tc.ctx, &pb.TranscribeSpeechRequest{
				SessionId: tc.sessionID,
				Audio:     []byte("audio-bytes"),
				MimeType:  "audio/webm",
			})
			_, turnErr := srv.SendTurn(tc.ctx, &pb.SendTurnRequest{
				SessionId: tc.sessionID,
				Input:     "hi",
			})

			require.Error(t, speechErr)
			require.Error(t, turnErr)
			assert.Equal(t, tc.wantCode, status.Code(speechErr))
			assert.Equal(t, status.Code(speechErr), status.Code(turnErr))
			assert.Equal(t, status.Convert(speechErr).Message(), status.Convert(turnErr).Message())
			assert.Zero(t, provider.callCount(), "no provider request may be made")
			assert.Zero(t, usageStore.beginCalls, "no speech_usage row may be opened")
			assert.Zero(t, usageStore.count(), "no speech_usage rows may exist")
		})
	}
}

func TestTranscribeSpeech_InputValidation(t *testing.T) {
	alice := transcribeSpeechUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	oversized := make([]byte, MaxSpeechAudioBytes+1)
	cases := []struct {
		name    string
		audio   []byte
		mime    string
		wantMsg string
	}{
		{"empty audio", nil, "audio/webm", "audio is required"},
		{"unknown format", []byte("audio"), "audio/ogg", "unsupported audio type"},
		{"over byte limit", oversized, "audio/webm", fmt.Sprintf("audio exceeds %d byte limit", MaxSpeechAudioBytes)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &transcribeSpeechUnitProvider{}
			usageStore := newTranscribeSpeechUnitUsageStore()
			srv := newTranscribeSpeechUnitServer(sess, provider, usageStore, SpeechConfig{})

			_, err := srv.TranscribeSpeech(transcribeSpeechUnitCallerCtx("alice"), &pb.TranscribeSpeechRequest{
				SessionId: sess.SessionID.String(),
				Audio:     tc.audio,
				MimeType:  tc.mime,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Equal(t, tc.wantMsg, status.Convert(err).Message())
			assert.Zero(t, provider.callCount())
			assert.Zero(t, usageStore.beginCalls)
			assert.Zero(t, usageStore.count())
		})
	}
}

func TestTranscribeSpeech_SuccessSettlesRowAndForwardsConfig(t *testing.T) {
	alice := transcribeSpeechUnitSubject("alice")
	cost42 := 0.00042
	zeroCost := 0.0
	gen1 := "gen-1"
	gen2 := "gen-2"
	cases := []struct {
		name         string
		cfg          SpeechConfig
		result       llm.TranscriptionResult
		wantText     string
		wantModel    string
		wantRestrict bool
	}{
		{
			name:         "default model and restriction off",
			cfg:          SpeechConfig{},
			result:       llm.TranscriptionResult{Text: "hello", GenerationID: &gen1, CostUSD: &cost42},
			wantText:     "hello",
			wantModel:    DefaultSpeechTranscriptionModel,
			wantRestrict: false,
		},
		{
			name:         "configured model and restriction on",
			cfg:          SpeechConfig{TranscriptionModel: "test/whisper-restricted", RestrictProviders: true},
			result:       llm.TranscriptionResult{Text: "bonjour", GenerationID: &gen2, CostUSD: &zeroCost},
			wantText:     "bonjour",
			wantModel:    "test/whisper-restricted",
			wantRestrict: true,
		},
		{
			name:         "whitespace text is empty and missing cost stays null",
			cfg:          SpeechConfig{},
			result:       llm.TranscriptionResult{Text: " \n\t "},
			wantText:     "",
			wantModel:    DefaultSpeechTranscriptionModel,
			wantRestrict: false,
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
			provider := &transcribeSpeechUnitProvider{
				fn: func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
					return tc.result, nil
				},
			}
			usageStore := newTranscribeSpeechUnitUsageStore()
			srv := newTranscribeSpeechUnitServer(sess, provider, usageStore, tc.cfg)
			audio := []byte("audio-bytes")

			resp, err := srv.TranscribeSpeech(transcribeSpeechUnitCallerCtx("alice"), &pb.TranscribeSpeechRequest{
				SessionId: sess.SessionID.String(),
				Audio:     audio,
				MimeType:  "audio/webm;codecs=opus",
			})
			require.NoError(t, err)
			assert.Equal(t, tc.wantText, resp.GetText())

			require.Equal(t, 1, provider.callCount())
			req := provider.lastRequest()
			assert.Equal(t, tc.wantModel, req.Model)
			assert.Equal(t, tc.wantRestrict, req.RestrictProviders)
			assert.Equal(t, "webm", req.Format)
			assert.Equal(t, audio, req.Audio)

			assert.Equal(t, 1, usageStore.beginCalls)
			assert.Equal(t, 1, usageStore.settleCalls)
			assert.Zero(t, usageStore.discardCalls)
			assert.Equal(t, 1, usageStore.count())

			row := usageStore.onlyRow(t)
			assert.Equal(t, sess.SessionID, row.sessionID)
			assert.Equal(t, alice, row.payer)
			assert.Equal(t, session.SpeechToText, row.direction)
			assert.Equal(t, tc.wantModel, row.model)
			assert.True(t, row.settled)
			if tc.result.GenerationID != nil {
				require.NotNil(t, row.generationID)
				assert.Equal(t, *tc.result.GenerationID, *row.generationID)
			} else {
				assert.Nil(t, row.generationID)
			}
			if tc.result.CostUSD != nil {
				require.NotNil(t, row.costUSD)
				assert.InDelta(t, *tc.result.CostUSD, *row.costUSD, 1e-12)
			} else {
				assert.Nil(t, row.costUSD)
			}
		})
	}
}

func TestTranscribeSpeech_ProviderErrorMapping(t *testing.T) {
	alice := transcribeSpeechUnitSubject("alice")
	gen := "gen-nq"
	restrictedModel := "test/restricted-model"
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
			name:        "timeout keeps row",
			providerErr: context.DeadlineExceeded,
			wantCode:    codes.DeadlineExceeded,
			wantMsg:     "speech transcription timed out",
			wantRows:    1,
			wantSettle:  1,
		},
		{
			name:        "generic provider failure keeps row",
			providerErr: errors.New("provider body SECRET-8812"),
			wantCode:    codes.Unavailable,
			wantMsg:     "speech transcription provider unavailable",
			wantRows:    1,
			wantSettle:  1,
		},
		{
			name:         "no qualifying provider fails precondition and discards",
			cfg:          SpeechConfig{TranscriptionModel: restrictedModel, RestrictProviders: true},
			providerErr:  &llm.SpeechError{NotCharged: true, NoQualifyingProvider: true, GenerationID: &gen},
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
			provider := &transcribeSpeechUnitProvider{
				fn: func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
					return llm.TranscriptionResult{}, tc.providerErr
				},
			}
			usageStore := newTranscribeSpeechUnitUsageStore()
			srv := newTranscribeSpeechUnitServer(sess, provider, usageStore, tc.cfg)

			_, err := srv.TranscribeSpeech(transcribeSpeechUnitCallerCtx("alice"), &pb.TranscribeSpeechRequest{
				SessionId: sess.SessionID.String(),
				Audio:     []byte("audio-SECRET-AUDIO-9911"),
				MimeType:  "audio/webm",
			})
			require.Error(t, err)
			assert.Equal(t, tc.wantCode, status.Code(err))
			assert.Equal(t, tc.wantMsg, status.Convert(err).Message())
			assert.NotContains(t, status.Convert(err).Message(), "SECRET-AUDIO-9911")
			assert.NotContains(t, status.Convert(err).Message(), "SECRET-8812")
			assert.Equal(t, 1, provider.callCount())
			assert.Equal(t, 1, usageStore.beginCalls)
			assert.Equal(t, tc.wantSettle, usageStore.settleCalls)
			assert.Equal(t, tc.wantDiscards, usageStore.discardCalls)
			assert.Equal(t, tc.wantRows, usageStore.count())
		})
	}
}

func TestTranscribeSpeech_BeginRequestFailureDoesNotCallProvider(t *testing.T) {
	alice := transcribeSpeechUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	provider := &transcribeSpeechUnitProvider{}
	usageStore := newTranscribeSpeechUnitUsageStore()
	usageStore.beginErr = errors.New("no open agent assignment")
	srv := newTranscribeSpeechUnitServer(sess, provider, usageStore, SpeechConfig{})

	_, err := srv.TranscribeSpeech(transcribeSpeechUnitCallerCtx("alice"), &pb.TranscribeSpeechRequest{
		SessionId: sess.SessionID.String(),
		Audio:     []byte("audio-bytes"),
		MimeType:  "audio/webm",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "record speech request")
	assert.Zero(t, provider.callCount())
	assert.Zero(t, usageStore.count())
	assert.Zero(t, usageStore.settleCalls)
	assert.Zero(t, usageStore.discardCalls)
}

func TestTranscribeSpeech_CallerCancelStillSettlesProviderCost(t *testing.T) {
	alice := transcribeSpeechUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	gen := "gen-detached"
	cost := 0.0042
	entered := make(chan struct{})
	release := make(chan struct{})
	var providerCtxErr error
	var providerHasDeadline bool
	var providerRemaining time.Duration
	provider := &transcribeSpeechUnitProvider{
		fn: func(ctx context.Context, _ llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
			close(entered)
			<-release
			providerCtxErr = ctx.Err()
			deadline, ok := ctx.Deadline()
			providerHasDeadline = ok
			if ok {
				providerRemaining = time.Until(deadline)
			}
			return llm.TranscriptionResult{Text: "disconnected still billed", GenerationID: &gen, CostUSD: &cost}, nil
		},
	}
	usageStore := newTranscribeSpeechUnitUsageStore()
	srv := newTranscribeSpeechUnitServer(sess, provider, usageStore, SpeechConfig{})

	ctx, cancel := context.WithCancel(transcribeSpeechUnitCallerCtx("alice"))
	defer cancel()
	type result struct {
		resp *pb.TranscribeSpeechResponse
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		resp, err := srv.TranscribeSpeech(ctx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(),
			Audio:     []byte("audio-bytes"),
			MimeType:  "audio/webm",
		})
		resultCh <- result{resp: resp, err: err}
	}()

	<-entered
	cancel()
	close(release)
	res := <-resultCh

	require.NoError(t, res.err)
	assert.Equal(t, "disconnected still billed", res.resp.GetText())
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
	require.NotNil(t, row.costUSD)
	assert.InDelta(t, cost, *row.costUSD, 1e-12)

	usageStore.mu.Lock()
	settleCtxErr := usageStore.lastSettleCtxErr
	settleHasDeadline := usageStore.lastSettleHasDeadline
	usageStore.mu.Unlock()
	assert.NoError(t, settleCtxErr, "cost update must be detached from caller cancellation")
	assert.True(t, settleHasDeadline, "cost update must carry its own timeout")
}

func TestTranscribeSpeech_LogsCarryNoAudio(t *testing.T) {
	alice := transcribeSpeechUnitSubject("alice")
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    alice,
		OnBehalfOf: alice,
		Status:     session.StatusRunning,
	}
	provider := &transcribeSpeechUnitProvider{
		fn: func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
			return llm.TranscriptionResult{}, errors.New("provider failed")
		},
	}
	usageStore := newTranscribeSpeechUnitUsageStore()
	srv := newTranscribeSpeechUnitServer(sess, provider, usageStore, SpeechConfig{})

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	_, err := srv.TranscribeSpeech(transcribeSpeechUnitCallerCtx("alice"), &pb.TranscribeSpeechRequest{
		SessionId: sess.SessionID.String(),
		Audio:     []byte("audio-SECRET-AUDIO-5521"),
		MimeType:  "audio/webm",
	})
	require.Error(t, err)
	assert.NotContains(t, status.Convert(err).Message(), "SECRET-AUDIO-5521")
	assert.True(t, strings.Contains(logs.String(), "speech transcription failed"), "handler log must be captured")
	assert.NotContains(t, logs.String(), "SECRET-AUDIO-5521")
}
