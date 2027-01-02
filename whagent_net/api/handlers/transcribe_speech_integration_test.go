//go:build integration

package handlers_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/openai/openai-go/v2/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

type transcribeSpeechIntegrationFixture struct {
	srv      *handlers.SessionServer
	store    *session.Store
	db       *dbtest.Postgres
	temporal *fakeTemporalClient
}

func newTranscribeSpeechIntegrationFixture(t *testing.T) *transcribeSpeechIntegrationFixture {
	t.Helper()
	ctx := context.Background()

	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Up())

	store := session.New(db.Pool, nil)
	temporal := &fakeTemporalClient{}
	srv := handlers.NewSessionServer(ctx, store, testIssuer, temporal, "test-task-queue", nil, nil, nil)
	srv.SetSpeechStore(store.Speech())
	return &transcribeSpeechIntegrationFixture{srv: srv, store: store, db: db, temporal: temporal}
}

func (f *transcribeSpeechIntegrationFixture) seedAgent(t *testing.T, ctx context.Context) *session.AgentDefinition {
	t.Helper()
	def := &session.AgentDefinition{
		AgentID:    "speech-test-agent",
		Model:      strPtr2("test-model"),
		ToolSet:    []session.ToolServerRef{},
		MaxTurns:   10,
		MaxCostUSD: 2.5,
	}
	require.NoError(t, f.store.AgentDefinitions().Upsert(ctx, def))
	return def
}

func (f *transcribeSpeechIntegrationFixture) createSession(t *testing.T, ctx context.Context, def *session.AgentDefinition, subject session.Subject, status session.Status) *session.Session {
	t.Helper()
	agentID := "speech-test-agent"
	if def != nil {
		agentID = def.AgentID
	}
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    subject,
		OnBehalfOf: subject,
		AgentID:    agentID,
		Model:      "test-model",
		Status:     session.StatusRunning,
	}
	require.NoError(t, f.store.Sessions().Create(ctx, sess))
	if status != session.StatusRunning {
		require.NoError(t, f.store.Sessions().UpdateStatus(ctx, sess.SessionID, status, nil))
	}
	if def != nil {
		require.NoError(t, f.store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	}
	return sess
}

type transcribeSpeechIntegrationProvider struct {
	mu      sync.Mutex
	calls   int
	lastReq llm.TranscriptionRequest
	fn      func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error)
}

func (p *transcribeSpeechIntegrationProvider) Transcribe(ctx context.Context, req llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
	p.mu.Lock()
	p.calls++
	p.lastReq = req
	fn := p.fn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	gen := "gen-default"
	cost := 0.001
	return llm.TranscriptionResult{Text: "ok", GenerationID: &gen, CostUSD: &cost}, nil
}

func (p *transcribeSpeechIntegrationProvider) Synthesize(ctx context.Context, req llm.SynthesisRequest) (llm.SynthesisResult, error) {
	return llm.SynthesisResult{}, fmt.Errorf("synthesis not stubbed")
}

func (p *transcribeSpeechIntegrationProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *transcribeSpeechIntegrationProvider) lastRequest() llm.TranscriptionRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastReq
}

func speechIntegrationRows(t *testing.T, ctx context.Context, db *dbtest.Postgres, sessionID uuid.UUID) []session.SpeechUsage {
	t.Helper()
	rows, err := db.Pool.Query(ctx, `
		SELECT id, session_id, agent_definition_id, payer_iss, payer_sub, direction,
		       model, requested_at, generation_id, cost_usd, unknown_cost_flagged_at
		FROM speech_usage
		WHERE session_id = $1
		ORDER BY requested_at, id
	`, sessionID)
	require.NoError(t, err)
	defer rows.Close()

	var out []session.SpeechUsage
	for rows.Next() {
		var u session.SpeechUsage
		var dir string
		require.NoError(t, rows.Scan(
			&u.ID, &u.SessionID, &u.AgentDefinitionID, &u.PayerIss, &u.PayerSub, &dir,
			&u.Model, &u.RequestedAt, &u.GenerationID, &u.CostUSD, &u.UnknownCostFlaggedAt,
		))
		u.Direction = session.SpeechDirection(dir)
		out = append(out, u)
	}
	require.NoError(t, rows.Err())
	return out
}

func speechIntegrationTotalRows(t *testing.T, ctx context.Context, db *dbtest.Postgres) int {
	t.Helper()
	var n int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM speech_usage`).Scan(&n))
	return n
}

func TestTranscribeSpeech_AuthorizationParityWithSendTurn(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	bob := session.Subject{Iss: testIssuer, Sub: "bob", Kind: session.SubjectKindHuman}
	aliceCtx := ctxAs(humanClaims("alice"))
	provider := &transcribeSpeechIntegrationProvider{}
	f.srv.SetSpeechClient(provider, handlers.SpeechConfig{TranscriptionModel: "test/whisper-model"})

	type testCase struct {
		name      string
		ctx       context.Context
		sessionID string
		wantCode  codes.Code
	}
	var cases []testCase

	missingIdentity := f.createSession(t, ctx, def, alice, session.StatusRunning)
	cases = append(cases, testCase{
		name:      "missing identity",
		ctx:       context.Background(),
		sessionID: missingIdentity.SessionID.String(),
		wantCode:  codes.Unauthenticated,
	})
	cases = append(cases, testCase{
		name:      "unknown session",
		ctx:       aliceCtx,
		sessionID: uuid.NewString(),
		wantCode:  codes.NotFound,
	})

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
	cases = append(cases, testCase{
		name:      "private session caller cannot read",
		ctx:       aliceCtx,
		sessionID: privateBob.SessionID.String(),
		wantCode:  codes.NotFound,
	})

	publicBob := f.createSession(t, ctx, def, bob, session.StatusRunning)
	cases = append(cases, testCase{
		name:      "readable session caller may not control",
		ctx:       aliceCtx,
		sessionID: publicBob.SessionID.String(),
		wantCode:  codes.PermissionDenied,
	})

	for _, terminal := range []session.Status{
		session.StatusDone,
		session.StatusStopped,
		session.StatusFailed,
		session.StatusCapped,
		session.StatusExpired,
	} {
		sess := f.createSession(t, ctx, def, alice, terminal)
		cases = append(cases, testCase{
			name:      "terminal " + string(terminal),
			ctx:       aliceCtx,
			sessionID: sess.SessionID.String(),
			wantCode:  codes.FailedPrecondition,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeProvider := provider.callCount()
			beforeRows := speechIntegrationTotalRows(t, ctx, f.db)
			beforeSignals := len(f.temporal.signalsSnapshot())

			_, speechErr := f.srv.TranscribeSpeech(tc.ctx, &pb.TranscribeSpeechRequest{
				SessionId: tc.sessionID,
				Audio:     []byte("audio-bytes"),
				MimeType:  "audio/webm",
			})
			_, turnErr := f.srv.SendTurn(tc.ctx, &pb.SendTurnRequest{
				SessionId: tc.sessionID,
				Input:     "hi",
			})

			require.Error(t, speechErr)
			require.Error(t, turnErr)
			assert.Equal(t, tc.wantCode, status.Code(speechErr))
			assert.Equal(t, status.Code(speechErr), status.Code(turnErr))
			assert.Equal(t, status.Convert(speechErr).Message(), status.Convert(turnErr).Message())
			assert.Equal(t, beforeProvider, provider.callCount(), "no provider request may be made")
			assert.Equal(t, beforeRows, speechIntegrationTotalRows(t, ctx, f.db), "no speech_usage row may be written")
			assert.Equal(t, beforeSignals, len(f.temporal.signalsSnapshot()), "SendTurn must not signal on a rejected call")
		})
	}
}

func TestTranscribeSpeech_SuccessRecordsSettledRowAndLeavesSessionUsageUnchanged(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	sess := f.createSession(t, ctx, def, alice, session.StatusRunning)
	require.NoError(t, f.store.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 1, Model: "test-model", CostUSD: 0.12,
	}))
	aliceCtx := ctxAs(humanClaims("alice"))

	beforeUsage, err := f.srv.GetSessionUsage(aliceCtx, &pb.GetSessionUsageRequest{SessionId: sess.SessionID.String()})
	require.NoError(t, err)
	require.Equal(t, int32(1), beforeUsage.GetUsage().GetTurnsUsed())
	require.InDelta(t, 0.12, beforeUsage.GetUsage().GetCostUsd(), 1e-9)

	gen := "gen-success"
	cost := 0.00042
	provider := &transcribeSpeechIntegrationProvider{
		fn: func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
			return llm.TranscriptionResult{Text: "hello world", GenerationID: &gen, CostUSD: &cost}, nil
		},
	}
	f.srv.SetSpeechClient(provider, handlers.SpeechConfig{TranscriptionModel: "test/whisper-model"})
	audio := []byte("audio-bytes")

	resp, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
		SessionId: sess.SessionID.String(),
		Audio:     audio,
		MimeType:  "audio/webm;codecs=opus",
	})
	require.NoError(t, err)
	assert.Equal(t, "hello world", resp.GetText())

	req := provider.lastRequest()
	assert.Equal(t, "test/whisper-model", req.Model)
	assert.False(t, req.RestrictProviders)
	assert.Equal(t, "webm", req.Format)
	assert.Equal(t, audio, req.Audio)

	rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
	require.Len(t, rows, 1)
	row := rows[0]
	assert.Equal(t, sess.SessionID, row.SessionID)
	assert.Equal(t, def.ID, row.AgentDefinitionID)
	assert.Equal(t, testIssuer, row.PayerIss)
	assert.Equal(t, "alice", row.PayerSub)
	assert.Equal(t, session.SpeechToText, row.Direction)
	assert.Equal(t, "test/whisper-model", row.Model)
	require.NotNil(t, row.GenerationID)
	assert.Equal(t, gen, *row.GenerationID)
	require.NotNil(t, row.CostUSD)
	assert.InDelta(t, cost, *row.CostUSD, 1e-12)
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

func TestTranscribeSpeech_ProviderOutcomes(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	alice := session.Subject{Iss: testIssuer, Sub: "alice", Kind: session.SubjectKindHuman}
	aliceCtx := ctxAs(humanClaims("alice"))
	newSession := func(t *testing.T) *session.Session {
		return f.createSession(t, ctx, def, alice, session.StatusRunning)
	}

	t.Run("no cost reported leaves cost null", func(t *testing.T) {
		sess := newSession(t)
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-nocost")
			io.WriteString(w, `{"text":"hello"}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{TranscriptionModel: "test/model"})

		resp, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
		})
		require.NoError(t, err)
		assert.Equal(t, "hello", resp.GetText())
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].GenerationID)
		assert.Equal(t, "gen-nocost", *rows[0].GenerationID)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("whitespace only text returns empty and settles", func(t *testing.T) {
		sess := newSession(t)
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-ws")
			io.WriteString(w, `{"text":"  \n\t ","usage":{"cost":0.001}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{TranscriptionModel: "test/model"})

		resp, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/mp4",
		})
		require.NoError(t, err)
		assert.Empty(t, resp.GetText())
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].CostUSD)
		assert.InDelta(t, 0.001, *rows[0].CostUSD, 1e-12)
	})

	t.Run("timeout keeps one unsettled row", func(t *testing.T) {
		sess := newSession(t)
		provider := &transcribeSpeechIntegrationProvider{
			fn: func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
				return llm.TranscriptionResult{}, context.DeadlineExceeded
			},
		}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{TranscriptionModel: "test/model"})

		_, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
		})
		require.Error(t, err)
		assert.Equal(t, codes.DeadlineExceeded, status.Code(err))
		assert.Equal(t, "speech transcription timed out", status.Convert(err).Message())
		assert.Equal(t, 1, provider.callCount())
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		assert.Nil(t, rows[0].GenerationID)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("5xx keeps one row with generation id", func(t *testing.T) {
		sess := newSession(t)
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-5xx")
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":{"message":"upstream exploded"}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{TranscriptionModel: "test/model"})

		_, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.Equal(t, "speech transcription provider unavailable", status.Convert(err).Message())
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].GenerationID)
		assert.Equal(t, "gen-5xx", *rows[0].GenerationID)
		assert.Nil(t, rows[0].CostUSD)
	})

	t.Run("4xx discards row", func(t *testing.T) {
		sess := newSession(t)
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"bad audio"}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{TranscriptionModel: "test/model"})

		_, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		assert.Empty(t, rows)
	})

	t.Run("restriction sends zdr and no qualifying provider fails clearly", func(t *testing.T) {
		sess := newSession(t)
		var hits int
		var gotBody map[string]any
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-nqp")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"message":"No endpoints found matching your data policy","code":404}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{
			TranscriptionModel: "test/restricted-model",
			RestrictProviders:  true,
		})

		_, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
		})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Equal(t, `no provider meeting the deployment's restriction serves the speech model "test/restricted-model"`, status.Convert(err).Message())
		assert.Equal(t, 1, hits, "no fallback request may be made")
		providerBody, _ := gotBody["provider"].(map[string]any)
		assert.Equal(t, true, providerBody["zdr"])
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		assert.Empty(t, rows)
	})

	t.Run("restriction off by default and default model used", func(t *testing.T) {
		sess := newSession(t)
		var gotBody map[string]any
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"text":"ok","usage":{"cost":0}}`)
		}))
		defer providerSrv.Close()
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(providerSrv.Client())), handlers.SpeechConfig{})

		resp, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
		})
		require.NoError(t, err)
		assert.Equal(t, "ok", resp.GetText())
		assert.Equal(t, handlers.DefaultSpeechTranscriptionModel, gotBody["model"])
		_, hasProvider := gotBody["provider"]
		assert.False(t, hasProvider, "provider restriction must be off by default")
		rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		assert.Equal(t, handlers.DefaultSpeechTranscriptionModel, rows[0].Model)
		require.NotNil(t, rows[0].CostUSD)
		assert.Zero(t, *rows[0].CostUSD)
	})

	t.Run("caller disconnect mid-call still settles real cost", func(t *testing.T) {
		sess := newSession(t)
		gen := "gen-disconnect"
		cost := 0.008
		entered := make(chan struct{})
		release := make(chan struct{})
		var providerCtxErr error
		provider := &transcribeSpeechIntegrationProvider{
			fn: func(providerCtx context.Context, _ llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
				close(entered)
				<-release
				providerCtxErr = providerCtx.Err()
				return llm.TranscriptionResult{Text: "disconnected", GenerationID: &gen, CostUSD: &cost}, nil
			},
		}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{TranscriptionModel: "test/model"})

		callCtx, cancel := context.WithCancel(aliceCtx)
		defer cancel()
		type result struct {
			resp *pb.TranscribeSpeechResponse
			err  error
		}
		resultCh := make(chan result, 1)
		go func() {
			resp, err := f.srv.TranscribeSpeech(callCtx, &pb.TranscribeSpeechRequest{
				SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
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
		assert.Equal(t, "disconnected", res.resp.GetText())
		assert.NoError(t, providerCtxErr, "provider call must survive caller cancellation")

		rows = speechIntegrationRows(t, ctx, f.db, sess.SessionID)
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].GenerationID)
		assert.Equal(t, gen, *rows[0].GenerationID)
		require.NotNil(t, rows[0].CostUSD)
		assert.InDelta(t, cost, *rows[0].CostUSD, 1e-12)
	})

	t.Run("begin request failure does not call provider", func(t *testing.T) {
		sess := f.createSession(t, ctx, nil, alice, session.StatusRunning)
		provider := &transcribeSpeechIntegrationProvider{}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{TranscriptionModel: "test/model"})

		_, err := f.srv.TranscribeSpeech(aliceCtx, &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(), Audio: []byte("audio"), MimeType: "audio/webm",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
		assert.Zero(t, provider.callCount())
		assert.Empty(t, speechIntegrationRows(t, ctx, f.db, sess.SessionID))
	})
}

func startTranscribeSpeechGRPC(t *testing.T, srv *handlers.SessionServer, serverOpts []grpc.ServerOption, clientOpts []grpc.DialOption) pb.SessionServiceClient {
	t.Helper()
	ctx := context.Background()

	unaryAuth, streamAuth, err := grpcauth.NewServerInterceptors(ctx, grpcauth.ServerConfig{Mode: grpcauth.AuthModeNone})
	require.NoError(t, err)

	opts := []grpc.ServerOption{
		grpc.MaxRecvMsgSize(17 << 20),
		grpc.ChainUnaryInterceptor(logging.NewUnaryServerLoggingInterceptor("grpc"), unaryAuth, handlers.RequireClaimsUnaryInterceptor),
		grpc.ChainStreamInterceptor(logging.NewStreamServerLoggingInterceptor("grpc"), streamAuth, handlers.RequireClaimsStreamInterceptor),
	}
	opts = append(opts, serverOpts...)

	lis := bufconn.Listen(20 << 20)
	grpcServer := grpc.NewServer(opts...)
	pb.RegisterSessionServiceServer(grpcServer, srv)
	go func() {
		_ = grpcServer.Serve(lis)
	}()

	dialer := func(context.Context, string) (net.Conn, error) { return lis.Dial() }
	dialOpts := []grpc.DialOption{
		grpc.WithContextDialer(dialer),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(17 << 20)),
	}
	dialOpts = append(dialOpts, clientOpts...)
	conn, err := grpc.NewClient("passthrough:///bufnet", dialOpts...)
	require.NoError(t, err)
	t.Cleanup(func() {
		conn.Close() //nolint:errcheck
		grpcServer.Stop()
	})
	return pb.NewSessionServiceClient(conn)
}

func TestTranscribeSpeech_RealGRPCAndSizeLimits(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	sess := f.createSession(t, ctx, def, devSubject, session.StatusRunning)
	gen := "gen-grpc"
	cost := 0.0001
	provider := &transcribeSpeechIntegrationProvider{
		fn: func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
			return llm.TranscriptionResult{Text: "ok", GenerationID: &gen, CostUSD: &cost}, nil
		},
	}
	f.srv.SetSpeechClient(provider, handlers.SpeechConfig{TranscriptionModel: "test/grpc-model"})
	client := startTranscribeSpeechGRPC(t, f.srv, nil, nil)

	audio := bytes.Repeat([]byte{0x0a}, 10<<20)
	resp, err := client.TranscribeSpeech(context.Background(), &pb.TranscribeSpeechRequest{
		SessionId: sess.SessionID.String(),
		Audio:     audio,
		MimeType:  "audio/webm",
	})
	require.NoError(t, err)
	assert.Equal(t, "ok", resp.GetText())
	assert.Equal(t, 1, provider.callCount())
	assert.Len(t, provider.lastRequest().Audio, 10<<20)
	rows := speechIntegrationRows(t, ctx, f.db, sess.SessionID)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].CostUSD)
	assert.InDelta(t, cost, *rows[0].CostUSD, 1e-12)

	oversized := make([]byte, handlers.MaxSpeechAudioBytes+1)
	_, err = client.TranscribeSpeech(context.Background(), &pb.TranscribeSpeechRequest{
		SessionId: sess.SessionID.String(),
		Audio:     oversized,
		MimeType:  "audio/webm",
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "audio exceeds")
	assert.Equal(t, 1, provider.callCount())
	assert.Len(t, speechIntegrationRows(t, ctx, f.db, sess.SessionID), 1)
}

type transcribeSpeechLogCapture struct {
	mu      sync.Mutex
	records []string
}

func (h *transcribeSpeechLogCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *transcribeSpeechLogCapture) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value.String())
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, b.String())
	h.mu.Unlock()
	return nil
}

func (h *transcribeSpeechLogCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *transcribeSpeechLogCapture) WithGroup(string) slog.Handler     { return h }

func (h *transcribeSpeechLogCapture) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.records, "\n")
}

func (h *transcribeSpeechLogCapture) Reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = nil
}

func transcribeSpeechSpansString(spans []tracetest.SpanStub) string {
	var b strings.Builder
	for _, sp := range spans {
		fmt.Fprintf(&b, "span=%s status=%v\n", sp.Name, sp.Status)
		for _, a := range sp.Attributes {
			fmt.Fprintf(&b, "attr=%s value=%v\n", a.Key, a.Value.AsInterface())
		}
	}
	return b.String()
}

func quoteSpeechSQLIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func assertSpeechMarkersAbsentFromDatabase(t *testing.T, ctx context.Context, db *dbtest.Postgres, markers ...string) {
	t.Helper()
	rows, err := db.Pool.Query(ctx, `
		SELECT table_name, column_name, data_type
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND data_type IN ('text', 'character varying', 'character', 'json', 'jsonb', 'bytea')
		ORDER BY table_name, column_name
	`)
	require.NoError(t, err)
	type column struct {
		table  string
		column string
		typ    string
	}
	var cols []column
	for rows.Next() {
		var c column
		require.NoError(t, rows.Scan(&c.table, &c.column, &c.typ))
		cols = append(cols, c)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	require.NotEmpty(t, cols)

	for _, c := range cols {
		table := quoteSpeechSQLIdent(c.table)
		column := quoteSpeechSQLIdent(c.column)
		for _, marker := range markers {
			var found bool
			var query string
			if c.typ == "bytea" {
				query = fmt.Sprintf(`SELECT EXISTS(SELECT 1 FROM %s WHERE encode(%s, 'escape') LIKE '%%' || $1 || '%%')`, table, column)
			} else {
				query = fmt.Sprintf(`SELECT EXISTS(SELECT 1 FROM %s WHERE strpos(%s::text, $1) > 0)`, table, column)
			}
			require.NoError(t, db.Pool.QueryRow(ctx, query, marker).Scan(&found))
			if found {
				t.Errorf("marker %q leaked into %s.%s", marker, c.table, c.column)
			}
		}
	}
}

func TestTranscribeSpeech_NoAudioLeakInDatabaseLogsOrSpans(t *testing.T) {
	f := newTranscribeSpeechIntegrationFixture(t)
	ctx := context.Background()
	def := f.seedAgent(t, ctx)
	sess := f.createSession(t, ctx, def, devSubject, session.StatusRunning)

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

	audioMarker := "SPEECH-AUDIO-MARKER-9f2c4e1bZZ"
	require.Zero(t, len(audioMarker)%3)
	b64Marker := base64.StdEncoding.EncodeToString([]byte(audioMarker))
	transcriptMarker := "TRANSCRIPT-SECRET-5521"
	providerBodyMarker := "PROVIDER-BODY-SECRET-8812"
	audio := append([]byte(audioMarker), 0x1a, 0x45, 0xdf, 0xa3, 0x00, 0x01, 0x02)
	require.True(t, strings.HasPrefix(base64.StdEncoding.EncodeToString(audio), b64Marker))

	assertNoLeak := func(t *testing.T, markers ...string) {
		t.Helper()
		logs := logCapture.String()
		require.NotEmpty(t, strings.TrimSpace(logs), "logs must be captured")
		spans := exporter.GetSpans()
		require.NotEmpty(t, spans, "spans must be captured")
		combined := logs + "\n" + transcribeSpeechSpansString(spans)
		for _, marker := range markers {
			assert.NotContains(t, combined, marker)
		}
		assertSpeechMarkersAbsentFromDatabase(t, ctx, f.db, markers...)
	}

	t.Run("success", func(t *testing.T) {
		logCapture.Reset()
		exporter.Reset()
		var requestBody []byte
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			requestBody = raw
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-leak-ok")
			io.WriteString(w, fmt.Sprintf(`{"text":%q,"usage":{"cost":0.001}}`, transcriptMarker))
		}))
		defer providerSrv.Close()
		transport := otelhttp.NewTransport(providerSrv.Client().Transport)
		httpClient := &http.Client{Transport: transport}
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(httpClient)), handlers.SpeechConfig{TranscriptionModel: "test/leak-model"})

		resp, err := client.TranscribeSpeech(context.Background(), &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(),
			Audio:     audio,
			MimeType:  "audio/webm",
		})
		require.NoError(t, err)
		assert.Equal(t, transcriptMarker, resp.GetText())

		var body map[string]any
		require.NoError(t, json.Unmarshal(requestBody, &body))
		for key := range body {
			assert.Contains(t, []string{"model", "input_audio", "provider"}, key)
		}
		inputAudio, ok := body["input_audio"].(map[string]any)
		require.True(t, ok, "provider request must carry inline input_audio")
		assert.Len(t, inputAudio, 2)
		assert.Contains(t, inputAudio, "data")
		assert.Contains(t, inputAudio, "format")
		assert.Equal(t, "webm", inputAudio["format"])
		assertNoLeak(t, audioMarker, b64Marker, transcriptMarker)
	})

	t.Run("failure", func(t *testing.T) {
		logCapture.Reset()
		exporter.Reset()
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-leak-fail")
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, fmt.Sprintf(`{"error":{"message":%q}}`, providerBodyMarker))
		}))
		defer providerSrv.Close()
		transport := otelhttp.NewTransport(providerSrv.Client().Transport)
		httpClient := &http.Client{Transport: transport}
		f.srv.SetSpeechClient(llm.NewClient("test-key", providerSrv.URL, option.WithHTTPClient(httpClient)), handlers.SpeechConfig{TranscriptionModel: "test/leak-model"})

		_, err := client.TranscribeSpeech(context.Background(), &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(),
			Audio:     audio,
			MimeType:  "audio/webm",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.NotContains(t, status.Convert(err).Message(), providerBodyMarker)
		assertNoLeak(t, audioMarker, b64Marker, providerBodyMarker)
	})

	t.Run("timeout", func(t *testing.T) {
		logCapture.Reset()
		exporter.Reset()
		provider := &transcribeSpeechIntegrationProvider{
			fn: func(context.Context, llm.TranscriptionRequest) (llm.TranscriptionResult, error) {
				return llm.TranscriptionResult{}, context.DeadlineExceeded
			},
		}
		f.srv.SetSpeechClient(provider, handlers.SpeechConfig{TranscriptionModel: "test/leak-model"})

		_, err := client.TranscribeSpeech(context.Background(), &pb.TranscribeSpeechRequest{
			SessionId: sess.SessionID.String(),
			Audio:     audio,
			MimeType:  "audio/webm",
		})
		require.Error(t, err)
		assert.Equal(t, codes.DeadlineExceeded, status.Code(err))
		assertNoLeak(t, audioMarker, b64Marker)
	})
}
