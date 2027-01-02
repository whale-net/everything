//go:build integration

package handlers_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/dbtest"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func speechCostPtr(v float64) *float64 { return &v }

func speechSeedTime(y int, m time.Month, d, h, mi int) time.Time {
	return time.Date(y, m, d, h, mi, 0, 0, time.UTC)
}

func noteSpeechPayer() session.Subject {
	return session.Subject{Iss: testIssuer, Sub: "speech-payer", Kind: session.SubjectKindHuman}
}

func seedSpeechReportRow(
	t *testing.T,
	ctx context.Context,
	store *session.Store,
	db *dbtest.Postgres,
	sessionID uuid.UUID,
	direction session.SpeechDirection,
	model string,
	at time.Time,
	cost *float64,
) uuid.UUID {
	t.Helper()
	id, err := store.Speech().BeginRequest(ctx, sessionID, noteSpeechPayer(), direction, model)
	require.NoError(t, err)
	if cost != nil {
		require.NoError(t, store.Speech().SettleRequest(ctx, id, nil, cost))
	}
	_, err = db.Pool.Exec(ctx, `UPDATE speech_usage SET requested_at = $2 WHERE id = $1`, id, at)
	require.NoError(t, err)
	return id
}

func speechRowKey(row *pb.SpeechUsageRow) struct{ period, direction string } {
	return struct{ period, direction string }{
		period:    row.GetPeriodStart(),
		direction: row.GetDirection().String(),
	}
}

// TestGetSpeechReport_RowsTotalsAndVisibility proves the handler returns
// speech spend grouped by period and direction with known-cost sums and
// unknown counts, and that a private session the caller cannot read changes
// neither amounts nor unknown counts while a private session the caller owns
// does.
func TestGetSpeechReport_RowsTotalsAndVisibility(t *testing.T) {
	client, store, db := newTestServerWithDB(t)
	ctx := context.Background()

	public := createSession(t, ctx, store, devSubject, session.StatusRunning)
	privateMine := createSessionWith(t, ctx, store, func(s *session.Session) {
		s.Subject = devSubject
		s.OnBehalfOf = devSubject
		s.PrivateSessions = true
	})
	privateOther := createSessionWith(t, ctx, store, func(s *session.Session) {
		s.Subject = otherSubject
		s.OnBehalfOf = otherSubject
		s.PrivateSessions = true
	})

	def := testAgentDefinition("speech-report-visibility-agent", 25, 5.0)
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	for _, sess := range []*session.Session{public, privateMine, privateOther} {
		require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	}

	seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.SpeechToText, "stt", speechSeedTime(2026, 1, 4, 12, 0), speechCostPtr(0.25))
	seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.SpeechToText, "stt", speechSeedTime(2026, 1, 4, 23, 30), nil)
	seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.SpeechToText, "stt", speechSeedTime(2026, 1, 5, 0, 30), speechCostPtr(0))
	seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.TextToSpeech, "tts", speechSeedTime(2026, 1, 5, 1, 0), speechCostPtr(1.5))
	seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.TextToSpeech, "tts", speechSeedTime(2026, 1, 5, 2, 0), nil)
	seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.SpeechToText, "stt", speechSeedTime(2026, 1, 6, 3, 0), nil)

	seedSpeechReportRow(t, ctx, store, db, privateMine.SessionID, session.TextToSpeech, "tts", speechSeedTime(2026, 1, 5, 4, 0), speechCostPtr(2.0))

	seedSpeechReportRow(t, ctx, store, db, privateOther.SessionID, session.SpeechToText, "stt", speechSeedTime(2026, 1, 5, 5, 0), speechCostPtr(99.0))
	seedSpeechReportRow(t, ctx, store, db, privateOther.SessionID, session.TextToSpeech, "tts", speechSeedTime(2026, 1, 5, 6, 0), nil)

	dayResp, err := client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_DAY})
	require.NoError(t, err)
	require.Len(t, dayResp.GetRows(), 4)

	rows := map[struct{ period, direction string }]*pb.SpeechUsageRow{}
	for _, r := range dayResp.GetRows() {
		rows[speechRowKey(r)] = r
	}

	jan4STT := rows[struct{ period, direction string }{"2026-01-04", pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT.String()}]
	require.NotNil(t, jan4STT)
	assert.Equal(t, int64(2), jan4STT.GetRequests())
	assert.Equal(t, int64(1), jan4STT.GetUnknownCostRequests())
	require.NotNil(t, jan4STT.KnownCostUsd)
	assert.InDelta(t, 0.25, *jan4STT.KnownCostUsd, 1e-9)

	jan5STT := rows[struct{ period, direction string }{"2026-01-05", pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT.String()}]
	require.NotNil(t, jan5STT, "the hidden private session's row must not appear under its own bucket")
	assert.Equal(t, int64(1), jan5STT.GetRequests(), "the hidden private session's known cost must be left out")
	assert.Equal(t, int64(0), jan5STT.GetUnknownCostRequests())
	require.NotNil(t, jan5STT.KnownCostUsd)
	assert.InDelta(t, 0.0, *jan5STT.KnownCostUsd, 1e-9)

	jan5TTS := rows[struct{ period, direction string }{"2026-01-05", pb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH.String()}]
	require.NotNil(t, jan5TTS)
	assert.Equal(t, int64(3), jan5TTS.GetRequests(), "the caller-owned private session is visible")
	assert.Equal(t, int64(1), jan5TTS.GetUnknownCostRequests())
	require.NotNil(t, jan5TTS.KnownCostUsd)
	assert.InDelta(t, 3.5, *jan5TTS.KnownCostUsd, 1e-9)

	jan6STT := rows[struct{ period, direction string }{"2026-01-06", pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT.String()}]
	require.NotNil(t, jan6STT)
	assert.Equal(t, int64(1), jan6STT.GetRequests())
	assert.Equal(t, int64(1), jan6STT.GetUnknownCostRequests())
	assert.Nil(t, jan6STT.KnownCostUsd, "a bucket with only unknown costs has no known-cost sum")

	totals := map[pb.SpeechDirection]*pb.SpeechUsageRow{}
	for _, r := range dayResp.GetTotals() {
		totals[r.GetDirection()] = r
	}
	sttTotal := totals[pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT]
	require.NotNil(t, sttTotal)
	assert.Equal(t, int64(4), sttTotal.GetRequests())
	assert.Equal(t, int64(2), sttTotal.GetUnknownCostRequests())
	require.NotNil(t, sttTotal.KnownCostUsd)
	assert.InDelta(t, 0.25, *sttTotal.KnownCostUsd, 1e-9)

	ttsTotal := totals[pb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH]
	require.NotNil(t, ttsTotal)
	assert.Equal(t, int64(3), ttsTotal.GetRequests())
	assert.Equal(t, int64(1), ttsTotal.GetUnknownCostRequests())
	require.NotNil(t, ttsTotal.KnownCostUsd)
	assert.InDelta(t, 3.5, *ttsTotal.KnownCostUsd, 1e-9)

	for _, p := range []pb.UsagePeriod{
		pb.UsagePeriod_USAGE_PERIOD_DAY,
		pb.UsagePeriod_USAGE_PERIOD_WEEK,
		pb.UsagePeriod_USAGE_PERIOD_MONTH,
		pb.UsagePeriod_USAGE_PERIOD_ALL_TIME,
	} {
		resp, err := client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: p})
		require.NoError(t, err)
		byDir := map[pb.SpeechDirection]*pb.SpeechUsageRow{}
		for _, r := range resp.GetTotals() {
			byDir[r.GetDirection()] = r
		}
		require.Equal(t, int64(4), byDir[pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT].GetRequests(), "period %s", p)
		require.Equal(t, int64(2), byDir[pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT].GetUnknownCostRequests(), "period %s", p)
		require.Equal(t, int64(3), byDir[pb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH].GetRequests(), "period %s", p)
		require.Equal(t, int64(1), byDir[pb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH].GetUnknownCostRequests(), "period %s", p)
	}

	_, err = client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: pb.UsagePeriod(99)})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

// TestGetSpeechReport_StaleUnknownWarning proves a NULL-cost record warns
// only once it is a day old, whatever period is requested, excludes sessions
// the caller cannot read, and stops counting after SettleRequest records a
// cost.
func TestGetSpeechReport_StaleUnknownWarning(t *testing.T) {
	client, store, db := newTestServerWithDB(t)
	ctx := context.Background()

	public := createSession(t, ctx, store, devSubject, session.StatusRunning)
	privateMine := createSessionWith(t, ctx, store, func(s *session.Session) {
		s.Subject = devSubject
		s.OnBehalfOf = devSubject
		s.PrivateSessions = true
	})
	privateOther := createSessionWith(t, ctx, store, func(s *session.Session) {
		s.Subject = otherSubject
		s.OnBehalfOf = otherSubject
		s.PrivateSessions = true
	})

	def := testAgentDefinition("speech-report-stale-agent", 25, 5.0)
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	for _, sess := range []*session.Session{public, privateMine, privateOther} {
		require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	}

	now := time.Now().UTC()
	seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.SpeechToText, "stt", now.Add(-23*time.Hour), nil)

	for _, p := range []pb.UsagePeriod{
		pb.UsagePeriod_USAGE_PERIOD_DAY,
		pb.UsagePeriod_USAGE_PERIOD_WEEK,
		pb.UsagePeriod_USAGE_PERIOD_ALL_TIME,
	} {
		resp, err := client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: p})
		require.NoError(t, err)
		assert.Equal(t, int64(0), resp.GetStaleUnknownCount(), "23 hours old must not warn, period %s", p)
	}

	stalePublic := seedSpeechReportRow(t, ctx, store, db, public.SessionID, session.SpeechToText, "stt", now.Add(-25*time.Hour), nil)

	for _, p := range []pb.UsagePeriod{
		pb.UsagePeriod_USAGE_PERIOD_DAY,
		pb.UsagePeriod_USAGE_PERIOD_WEEK,
		pb.UsagePeriod_USAGE_PERIOD_ALL_TIME,
	} {
		resp, err := client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: p})
		require.NoError(t, err)
		assert.Equal(t, int64(1), resp.GetStaleUnknownCount(), "past 24 hours must warn whatever the period, period %s", p)
	}

	seedSpeechReportRow(t, ctx, store, db, privateOther.SessionID, session.SpeechToText, "stt", now.Add(-25*time.Hour), nil)
	resp, err := client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_ALL_TIME})
	require.NoError(t, err)
	assert.Equal(t, int64(1), resp.GetStaleUnknownCount(), "an unreadable private session's stale row must not warn")

	seedSpeechReportRow(t, ctx, store, db, privateMine.SessionID, session.SpeechToText, "stt", now.Add(-25*time.Hour), nil)
	resp, err = client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_ALL_TIME})
	require.NoError(t, err)
	assert.Equal(t, int64(2), resp.GetStaleUnknownCount(), "a caller-owned private session's stale row does warn")

	require.NoError(t, store.Speech().SettleRequest(ctx, stalePublic, nil, speechCostPtr(0.5)))
	resp, err = client.GetSpeechReport(ctx, &pb.GetSpeechReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_ALL_TIME})
	require.NoError(t, err)
	assert.Equal(t, int64(1), resp.GetStaleUnknownCount(), "settling a cost drops it from the warning count")

	byDir := map[pb.SpeechDirection]*pb.SpeechUsageRow{}
	for _, r := range resp.GetTotals() {
		byDir[r.GetDirection()] = r
	}
	stt := byDir[pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT]
	require.NotNil(t, stt)
	assert.Equal(t, int64(2), stt.GetUnknownCostRequests())
	require.NotNil(t, stt.KnownCostUsd)
	assert.InDelta(t, 0.5, *stt.KnownCostUsd, 1e-9)
}

// TestGetUsageReport_UnchangedBySpeechRecords proves speech_usage rows never
// alter the model usage report.
func TestGetUsageReport_UnchangedBySpeechRecords(t *testing.T) {
	client, store, db := newTestServerWithDB(t)
	ctx := context.Background()

	sess := createSession(t, ctx, store, devSubject, session.StatusRunning)
	def := testAgentDefinition("speech-report-usage-agent", 25, 5.0)
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	require.NoError(t, store.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 1, Model: "test-model",
		PromptTokens: 100, CompletionTokens: 50, CostUSD: 0.25,
	}))

	req := &pb.GetUsageReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_DAY, ByAgent: true, ByModel: true}
	before, err := client.GetUsageReport(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, int64(1), before.GetTotal().GetTurns())
	assert.InDelta(t, 0.25, before.GetTotal().GetCostUsd(), 1e-9)

	now := time.Now().UTC()
	seedSpeechReportRow(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt", now, speechCostPtr(5.0))
	seedSpeechReportRow(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts", now, nil)

	after, err := client.GetUsageReport(ctx, req)
	require.NoError(t, err)
	assert.True(t, proto.Equal(before, after), "speech records must not change GetUsageReport: before=%v after=%v", before, after)
}
