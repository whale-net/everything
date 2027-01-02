//go:build integration

package session_test

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/whagent_net/session"
)

func speechFloatPtr(v float64) *float64 { return &v }

func speechUsageAt(y int, m time.Month, d, h, mi int) time.Time {
	return time.Date(y, m, d, h, mi, 0, 0, time.UTC)
}

func readSpeechUsageRow(t *testing.T, ctx context.Context, db *dbtest.Postgres, id uuid.UUID) session.SpeechUsage {
	t.Helper()
	var u session.SpeechUsage
	var dir string
	err := db.Pool.QueryRow(ctx, `
		SELECT id, session_id, agent_definition_id, payer_iss, payer_sub, direction,
		       model, requested_at, generation_id, cost_usd, unknown_cost_flagged_at
		FROM speech_usage WHERE id = $1
	`, id).Scan(
		&u.ID, &u.SessionID, &u.AgentDefinitionID, &u.PayerIss, &u.PayerSub, &dir,
		&u.Model, &u.RequestedAt, &u.GenerationID, &u.CostUSD, &u.UnknownCostFlaggedAt,
	)
	require.NoError(t, err)
	u.Direction = session.SpeechDirection(dir)
	return u
}

func speechUsageCount(t *testing.T, ctx context.Context, db *dbtest.Postgres, sessionID uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM speech_usage WHERE session_id = $1`, sessionID).Scan(&n))
	return n
}

func seedSpeechUsage(t *testing.T, ctx context.Context, s *session.Store, db *dbtest.Postgres, sessionID uuid.UUID, payer session.Subject, direction session.SpeechDirection, model string, at time.Time, cost *float64) uuid.UUID {
	t.Helper()
	id, err := s.Speech().BeginRequest(ctx, sessionID, payer, direction, model)
	require.NoError(t, err)
	if cost != nil {
		require.NoError(t, s.Speech().SettleRequest(ctx, id, nil, cost))
	}
	_, err = db.Pool.Exec(ctx, `UPDATE speech_usage SET requested_at = $2 WHERE id = $1`, id, at)
	require.NoError(t, err)
	return id
}

func speechUsagePayer() session.Subject {
	return session.Subject{Iss: "https://issuer.example.com", Sub: "speech-payer", Kind: session.SubjectKindHuman}
}

func TestSpeechUsage_BeginSettleRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	def := assignNewAgent(t, ctx, s, sess, "speech-agent-roundtrip")
	payer := speechUsagePayer()
	before := time.Now().Add(-time.Second)

	id, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "openai/whisper-1")
	require.NoError(t, err)

	begun := readSpeechUsageRow(t, ctx, db, id)
	assert.Equal(t, id, begun.ID)
	assert.Equal(t, sess.SessionID, begun.SessionID)
	assert.Equal(t, def.ID, begun.AgentDefinitionID)
	assert.Equal(t, payer.Iss, begun.PayerIss)
	assert.Equal(t, payer.Sub, begun.PayerSub)
	assert.Equal(t, session.SpeechToText, begun.Direction)
	assert.Equal(t, "openai/whisper-1", begun.Model)
	assert.WithinDuration(t, before, begun.RequestedAt, 2*time.Second)
	assert.Nil(t, begun.GenerationID)
	assert.Nil(t, begun.CostUSD)
	assert.Nil(t, begun.UnknownCostFlaggedAt)

	gen := "gen-roundtrip"
	cost := 0.0000033
	require.NoError(t, s.Speech().SettleRequest(ctx, id, &gen, &cost))

	settled := readSpeechUsageRow(t, ctx, db, id)
	require.NotNil(t, settled.GenerationID)
	assert.Equal(t, gen, *settled.GenerationID)
	require.NotNil(t, settled.CostUSD)
	assert.InDelta(t, cost, *settled.CostUSD, 1e-12, "NUMERIC(18,10) must keep sub-cent speech costs")
	assert.Equal(t, 1, speechUsageCount(t, ctx, db, sess.SessionID))
}

func TestSpeechUsage_UnknownAndZeroCostsStayDistinct(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "speech-agent-unknown")
	payer := speechUsagePayer()

	unsettled, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)
	assert.Nil(t, readSpeechUsageRow(t, ctx, db, unsettled).CostUSD, "Begin leaves cost unknown")

	nilSettled, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)
	require.NoError(t, s.Speech().SettleRequest(ctx, nilSettled, nil, nil))
	assert.Nil(t, readSpeechUsageRow(t, ctx, db, nilSettled).CostUSD, "settling with a nil cost leaves it unknown")

	zeroSettled, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.TextToSpeech, "tts-model")
	require.NoError(t, err)
	require.NoError(t, s.Speech().SettleRequest(ctx, zeroSettled, nil, speechFloatPtr(0)))
	zeroRow := readSpeechUsageRow(t, ctx, db, zeroSettled)
	require.NotNil(t, zeroRow.CostUSD, "a reported zero cost is known, not NULL")
	assert.Equal(t, 0.0, *zeroRow.CostUSD)

	tinySettled, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)
	require.NoError(t, s.Speech().SettleRequest(ctx, tinySettled, nil, speechFloatPtr(0.0000033)))
	tinyRow := readSpeechUsageRow(t, ctx, db, tinySettled)
	require.NotNil(t, tinyRow.CostUSD)
	assert.NotZero(t, *tinyRow.CostUSD, "a $0.0000033 request must not round to zero")
	assert.InDelta(t, 0.0000033, *tinyRow.CostUSD, 1e-12)
}

func TestSpeechUsage_SettleUpdatesSameRowWithoutTouchingRequestTimeOrKnownCost(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "speech-agent-settle")
	payer := speechUsagePayer()

	id, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.TextToSpeech, "tts-model")
	require.NoError(t, err)
	fixed := speechUsageAt(2026, 1, 4, 23, 30)
	_, err = db.Pool.Exec(ctx, `UPDATE speech_usage SET requested_at = $2 WHERE id = $1`, id, fixed)
	require.NoError(t, err)

	gen := "gen-settle"
	cost := 0.5
	require.NoError(t, s.Speech().SettleRequest(ctx, id, &gen, &cost))
	settled := readSpeechUsageRow(t, ctx, db, id)
	assert.True(t, settled.RequestedAt.Equal(fixed), "SettleRequest must not change requested_at")
	assert.Equal(t, 1, speechUsageCount(t, ctx, db, sess.SessionID))

	require.NoError(t, s.Speech().SettleRequest(ctx, id, nil, nil))
	after := readSpeechUsageRow(t, ctx, db, id)
	require.NotNil(t, after.CostUSD)
	assert.Equal(t, cost, *after.CostUSD, "a known cost must not be overwritten by NULL")
	require.NotNil(t, after.GenerationID)
	assert.Equal(t, gen, *after.GenerationID)
	assert.True(t, after.RequestedAt.Equal(fixed))
	assert.Equal(t, 1, speechUsageCount(t, ctx, db, sess.SessionID))
}

func TestSpeechUsage_BeginCapturesSessionAgentAtCallTime(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	defA := assignNewAgent(t, ctx, s, sess, "speech-agent-old")
	payer := speechUsagePayer()

	first, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)

	defB := upsertAgent(t, ctx, s, "speech-agent-new")
	require.NoError(t, s.AgentDefinitions().AssignToSession(ctx, sess.SessionID, defB.ID))
	second, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)

	assert.Equal(t, defA.ID, readSpeechUsageRow(t, ctx, db, first).AgentDefinitionID, "row keeps the definition open at Begin time")
	assert.Equal(t, defB.ID, readSpeechUsageRow(t, ctx, db, second).AgentDefinitionID)
	assert.Equal(t, defA.ID, readSpeechUsageRow(t, ctx, db, first).AgentDefinitionID, "later reassignment must not change an earlier row")

	noAgent := createTestSession(t, ctx, s)
	_, err = s.Speech().BeginRequest(ctx, noAgent.SessionID, payer, session.SpeechToText, "stt-model")
	require.Error(t, err, "BeginRequest needs an open session_agent assignment")
	assert.Zero(t, speechUsageCount(t, ctx, db, noAgent.SessionID))
}

func TestSpeechUsage_DoesNotAffectTurnUsageSummaryOrCost(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "speech-agent-usage")
	payer := speechUsagePayer()

	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 1, Model: "turn-model", CostUSD: 0.25,
	}))
	beforeSummary, err := s.Usage().Summary(ctx, sess.SessionID)
	require.NoError(t, err)
	beforeCost, err := s.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)

	id, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)
	require.NoError(t, s.Speech().SettleRequest(ctx, id, nil, speechFloatPtr(1.25)))
	assert.Equal(t, 1, speechUsageCount(t, ctx, db, sess.SessionID))

	afterSummary, err := s.Usage().Summary(ctx, sess.SessionID)
	require.NoError(t, err)
	afterCost, err := s.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, beforeSummary, afterSummary)
	assert.Equal(t, beforeCost, afterCost)
	assert.Equal(t, 1, afterSummary.TurnsUsed)
	assert.InDelta(t, 0.25, afterCost, 1e-9)

	onlySpeech := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, onlySpeech, "speech-agent-usage-only")
	id, err = s.Speech().BeginRequest(ctx, onlySpeech.SessionID, payer, session.TextToSpeech, "tts-model")
	require.NoError(t, err)
	require.NoError(t, s.Speech().SettleRequest(ctx, id, nil, speechFloatPtr(2.0)))

	summary, err := s.Usage().Summary(ctx, onlySpeech.SessionID)
	require.NoError(t, err)
	cost, err := s.Usage().SumCost(ctx, onlySpeech.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 0, summary.TurnsUsed)
	assert.Equal(t, 0.0, summary.CostUSD)
	assert.Equal(t, 0.0, cost)
}

func TestSpeechUsage_DiscardOnlyDeletesUnpricedRows(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "speech-agent-discard")
	payer := speechUsagePayer()

	priced, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)
	require.NoError(t, s.Speech().SettleRequest(ctx, priced, nil, speechFloatPtr(0.75)))
	require.Error(t, s.Speech().DiscardRequest(ctx, priced), "a row with a cost must be refused")
	assert.Equal(t, 1, speechUsageCount(t, ctx, db, sess.SessionID))

	unpriced, err := s.Speech().BeginRequest(ctx, sess.SessionID, payer, session.SpeechToText, "stt-model")
	require.NoError(t, err)
	assert.Equal(t, 2, speechUsageCount(t, ctx, db, sess.SessionID))
	require.NoError(t, s.Speech().DiscardRequest(ctx, unpriced))
	assert.Equal(t, 1, speechUsageCount(t, ctx, db, sess.SessionID), "only the unpriced row is deleted")
	require.Error(t, s.Speech().DiscardRequest(ctx, unpriced), "discarding a missing row must fail")
}

func TestSpeechUsage_ReportBucketsUnknownsAndVisibility(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	public := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, public, "speech-agent-report")
	private := newPrivateSessionRow(t, ctx, s, privateStarter, privateOwner, true, nil)
	assignNewAgent(t, ctx, s, private, "speech-agent-report-private")
	payer := speechUsagePayer()

	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", speechUsageAt(2026, 1, 4, 12, 0), nil)
	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", speechUsageAt(2026, 1, 4, 23, 30), speechFloatPtr(0.25))
	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.TextToSpeech, "tts-model", speechUsageAt(2026, 1, 5, 1, 0), nil)
	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.TextToSpeech, "tts-model", speechUsageAt(2026, 1, 5, 2, 0), speechFloatPtr(1.5))
	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", speechUsageAt(2026, 1, 5, 3, 0), speechFloatPtr(0))
	seedSpeechUsage(t, ctx, s, db, private.SessionID, payer, session.SpeechToText, "stt-model", speechUsageAt(2026, 1, 5, 4, 0), speechFloatPtr(2.0))

	type bucketKey struct {
		period    string
		direction session.SpeechDirection
	}
	byBucket := func(rows []session.SpeechUsageReportRow) map[bucketKey]session.SpeechUsageReportRow {
		out := make(map[bucketKey]session.SpeechUsageReportRow, len(rows))
		for _, r := range rows {
			out[bucketKey{r.PeriodStart, r.Direction}] = r
		}
		return out
	}
	byDirection := func(rows []session.SpeechUsageReportRow) map[session.SpeechDirection]session.SpeechUsageReportRow {
		out := make(map[session.SpeechDirection]session.SpeechUsageReportRow, len(rows))
		for _, r := range rows {
			out[r.Direction] = r
		}
		return out
	}

	strangerVis := session.SessionVisibility{Caller: privateOther}
	rep, err := s.Speech().SpeechReport(ctx, session.UsagePeriodDay, strangerVis)
	require.NoError(t, err)
	assert.Len(t, rep.Rows, 3)
	buckets := byBucket(rep.Rows)
	jan4STT, ok := buckets[bucketKey{"2026-01-04", session.SpeechToText}]
	require.True(t, ok)
	assert.Equal(t, int64(2), jan4STT.Requests)
	assert.Equal(t, int64(1), jan4STT.UnknownCostRequests)
	require.NotNil(t, jan4STT.KnownCostUSD)
	assert.InDelta(t, 0.25, *jan4STT.KnownCostUSD, 1e-9)

	jan5STT, ok := buckets[bucketKey{"2026-01-05", session.SpeechToText}]
	require.True(t, ok)
	assert.Equal(t, int64(1), jan5STT.Requests, "the unreadable private session's row must be left out")
	assert.Equal(t, int64(0), jan5STT.UnknownCostRequests)
	require.NotNil(t, jan5STT.KnownCostUSD)
	assert.Equal(t, 0.0, *jan5STT.KnownCostUSD)

	jan5TTS, ok := buckets[bucketKey{"2026-01-05", session.TextToSpeech}]
	require.True(t, ok)
	assert.Equal(t, int64(2), jan5TTS.Requests)
	assert.Equal(t, int64(1), jan5TTS.UnknownCostRequests)
	require.NotNil(t, jan5TTS.KnownCostUSD)
	assert.InDelta(t, 1.5, *jan5TTS.KnownCostUSD, 1e-9)

	totals := byDirection(rep.Totals)
	assert.Len(t, rep.Totals, 2)
	sttTotal := totals[session.SpeechToText]
	assert.Equal(t, int64(3), sttTotal.Requests)
	assert.Equal(t, int64(1), sttTotal.UnknownCostRequests)
	require.NotNil(t, sttTotal.KnownCostUSD)
	assert.InDelta(t, 0.25, *sttTotal.KnownCostUSD, 1e-9)
	ttsTotal := totals[session.TextToSpeech]
	assert.Equal(t, int64(2), ttsTotal.Requests)
	assert.Equal(t, int64(1), ttsTotal.UnknownCostRequests)
	require.NotNil(t, ttsTotal.KnownCostUSD)
	assert.InDelta(t, 1.5, *ttsTotal.KnownCostUSD, 1e-9)

	ownerVis := session.SessionVisibility{Caller: privateOwner}
	ownerRep, err := s.Speech().SpeechReport(ctx, session.UsagePeriodDay, ownerVis)
	require.NoError(t, err)
	ownerBuckets := byBucket(ownerRep.Rows)
	ownerJan5STT := ownerBuckets[bucketKey{"2026-01-05", session.SpeechToText}]
	assert.Equal(t, int64(2), ownerJan5STT.Requests, "the private session's row is visible to its owner")
	assert.Equal(t, int64(0), ownerJan5STT.UnknownCostRequests)
	require.NotNil(t, ownerJan5STT.KnownCostUSD)
	assert.InDelta(t, 2.0, *ownerJan5STT.KnownCostUSD, 1e-9)
	ownerTotals := byDirection(ownerRep.Totals)
	require.NotNil(t, ownerTotals[session.SpeechToText].KnownCostUSD)
	assert.InDelta(t, 2.25, *ownerTotals[session.SpeechToText].KnownCostUSD, 1e-9)
}

func TestSpeechUsage_ReportPeriodBucketsAndNilKnownSums(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "speech-agent-period")
	payer := speechUsagePayer()
	vis := session.SessionVisibility{Caller: sess.Subject}

	seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "stt-model", speechUsageAt(2026, 1, 4, 23, 30), speechFloatPtr(1.0))
	seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "stt-model", speechUsageAt(2026, 1, 5, 0, 30), nil)
	seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.TextToSpeech, "tts-model", speechUsageAt(2026, 3, 15, 10, 0), nil)

	weekRep, err := s.Speech().SpeechReport(ctx, session.UsagePeriodWeek, vis)
	require.NoError(t, err)
	weekRows := map[[2]string]session.SpeechUsageReportRow{}
	for _, r := range weekRep.Rows {
		weekRows[[2]string{r.PeriodStart, string(r.Direction)}] = r
	}
	isoWeekDec29 := weekRows[[2]string{"2025-12-29", string(session.SpeechToText)}]
	assert.Equal(t, int64(1), isoWeekDec29.Requests)
	require.NotNil(t, isoWeekDec29.KnownCostUSD)
	assert.Equal(t, 1.0, *isoWeekDec29.KnownCostUSD)
	isoWeekJan5 := weekRows[[2]string{"2026-01-05", string(session.SpeechToText)}]
	assert.Equal(t, int64(1), isoWeekJan5.Requests)
	assert.Equal(t, int64(1), isoWeekJan5.UnknownCostRequests)
	assert.Nil(t, isoWeekJan5.KnownCostUSD, "a direction/bucket with only unknown costs has a nil sum")
	isoWeekMar9 := weekRows[[2]string{"2026-03-09", string(session.TextToSpeech)}]
	assert.Equal(t, int64(1), isoWeekMar9.Requests)
	assert.Nil(t, isoWeekMar9.KnownCostUSD)

	monthRep, err := s.Speech().SpeechReport(ctx, session.UsagePeriodMonth, vis)
	require.NoError(t, err)
	monthRows := map[[2]string]session.SpeechUsageReportRow{}
	for _, r := range monthRep.Rows {
		monthRows[[2]string{r.PeriodStart, string(r.Direction)}] = r
	}
	janM := monthRows[[2]string{"2026-01-01", string(session.SpeechToText)}]
	assert.Equal(t, int64(2), janM.Requests)
	assert.Equal(t, int64(1), janM.UnknownCostRequests)
	require.NotNil(t, janM.KnownCostUSD)
	assert.Equal(t, 1.0, *janM.KnownCostUSD)
	marM := monthRows[[2]string{"2026-03-01", string(session.TextToSpeech)}]
	assert.Equal(t, int64(1), marM.Requests)
	assert.Equal(t, int64(1), marM.UnknownCostRequests)
	assert.Nil(t, marM.KnownCostUSD, "no known cost means nil, not zero")

	for _, period := range []session.UsagePeriod{session.UsagePeriodAllTime, session.UsagePeriodNone} {
		rep, err := s.Speech().SpeechReport(ctx, period, vis)
		require.NoError(t, err)
		totals := map[session.SpeechDirection]session.SpeechUsageReportRow{}
		for _, r := range rep.Totals {
			totals[r.Direction] = r
		}
		assert.Equal(t, int64(2), totals[session.SpeechToText].Requests)
		assert.Equal(t, int64(1), totals[session.SpeechToText].UnknownCostRequests)
		require.NotNil(t, totals[session.SpeechToText].KnownCostUSD)
		assert.Equal(t, 1.0, *totals[session.SpeechToText].KnownCostUSD)
		assert.Equal(t, int64(1), totals[session.TextToSpeech].Requests)
		assert.Equal(t, int64(1), totals[session.TextToSpeech].UnknownCostRequests)
		assert.Nil(t, totals[session.TextToSpeech].KnownCostUSD)
	}
}

func TestSpeechUsage_CountStaleUnknownFiltersAgeCostAndVisibility(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	public := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, public, "speech-agent-stale")
	private := newPrivateSessionRow(t, ctx, s, privateStarter, privateOwner, true, nil)
	assignNewAgent(t, ctx, s, private, "speech-agent-stale-private")
	payer := speechUsagePayer()

	now := time.Now()
	old := now.Add(-2 * time.Hour)
	young := now.Add(-10 * time.Minute)

	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "m", old, nil)
	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "m", young, nil)
	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "m", old, speechFloatPtr(0.5))
	seedSpeechUsage(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "m", old, speechFloatPtr(0))
	seedSpeechUsage(t, ctx, s, db, private.SessionID, payer, session.SpeechToText, "m", old, nil)

	strangerVis := session.SessionVisibility{Caller: privateOther}
	n, err := s.Speech().CountStaleUnknown(ctx, strangerVis, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "young rows, priced rows and unreadable private sessions are excluded")

	ownerVis := session.SessionVisibility{Caller: privateOwner}
	n, err = s.Speech().CountStaleUnknown(ctx, ownerVis, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(2), n, "the owner sees both stale unknown rows")
}

func TestSpeechUsage_FlagStaleUnknownReportsOnceAndRollsBackOnReportError(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "speech-agent-flag")
	payer := speechUsagePayer()
	old := time.Now().Add(-2 * time.Hour)

	first := seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "m", old.Add(-time.Minute), nil)
	second := seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "m", old, nil)

	reported := 0
	_, err := s.Speech().FlagStaleUnknown(ctx, time.Hour, 0, func(session.SpeechUsage) error {
		reported++
		if reported == 2 {
			return errors.New("report down")
		}
		return nil
	})
	require.Error(t, err)
	assert.Equal(t, 2, reported)
	assert.Nil(t, readSpeechUsageRow(t, ctx, db, first).UnknownCostFlaggedAt, "a report error must leave the row unflagged")
	assert.Nil(t, readSpeechUsageRow(t, ctx, db, second).UnknownCostFlaggedAt, "a report error must roll back earlier marks too")

	var seen []uuid.UUID
	n, err := s.Speech().FlagStaleUnknown(ctx, time.Hour, 0, func(u session.SpeechUsage) error {
		seen = append(seen, u.ID)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.ElementsMatch(t, []uuid.UUID{first, second}, seen)
	assert.NotNil(t, readSpeechUsageRow(t, ctx, db, first).UnknownCostFlaggedAt)
	assert.NotNil(t, readSpeechUsageRow(t, ctx, db, second).UnknownCostFlaggedAt)

	var again []uuid.UUID
	n, err = s.Speech().FlagStaleUnknown(ctx, time.Hour, 0, func(u session.SpeechUsage) error {
		again = append(again, u.ID)
		return nil
	})
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Empty(t, again, "an already flagged row is never reported again")
}

func TestSpeechUsage_FlagStaleUnknownLimitAndConcurrentCalls(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "speech-agent-flag-limit")
	payer := speechUsagePayer()
	old := time.Now().Add(-2 * time.Hour)

	a := seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "m", old.Add(-2*time.Minute), nil)
	b := seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "m", old.Add(-time.Minute), nil)
	c := seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "m", old, nil)

	var limited []uuid.UUID
	n, err := s.Speech().FlagStaleUnknown(ctx, time.Hour, 2, func(u session.SpeechUsage) error {
		limited = append(limited, u.ID)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 2, n, "limit caps one call's rows")
	assert.Len(t, limited, 2)

	d := seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "m", old.Add(time.Minute), nil)
	e := seedSpeechUsage(t, ctx, s, db, sess.SessionID, payer, session.SpeechToText, "m", old.Add(2*time.Minute), nil)

	// A holds one row's lock in its report callback while B claims a different row.
	rowA := make(chan uuid.UUID, 1)
	doneA := make(chan error, 1)
	releaseA := make(chan struct{})
	go func() {
		_, errA := s.Speech().FlagStaleUnknown(ctx, time.Hour, 1, func(u session.SpeechUsage) error {
			rowA <- u.ID
			<-releaseA
			return nil
		})
		doneA <- errA
	}()

	var lockedID uuid.UUID
	select {
	case lockedID = <-rowA:
	case err := <-doneA:
		require.NoError(t, err, "the concurrent caller exited before reporting")
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the first concurrent caller to report")
	}

	var concurrent []uuid.UUID
	n, err = s.Speech().FlagStaleUnknown(ctx, time.Hour, 1, func(u session.SpeechUsage) error {
		concurrent = append(concurrent, u.ID)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, n, "the second caller skips the locked row and reports a different one")
	require.Len(t, concurrent, 1)
	assert.NotEqual(t, lockedID, concurrent[0])
	close(releaseA)
	require.NoError(t, <-doneA)

	var last []uuid.UUID
	n, err = s.Speech().FlagStaleUnknown(ctx, time.Hour, 1, func(u session.SpeechUsage) error {
		last = append(last, u.ID)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, n, "the last unflagged stale row is reported by the next call")
	require.Len(t, last, 1)

	combined := append(append(append([]uuid.UUID{}, limited...), lockedID), concurrent[0])
	combined = append(combined, last[0])
	seen := map[uuid.UUID]int{}
	for _, id := range combined {
		seen[id]++
	}
	assert.Len(t, seen, 5)
	for _, id := range []uuid.UUID{a, b, c, d, e} {
		assert.Equal(t, 1, seen[id], "row %s must be reported exactly once", id)
		assert.NotNil(t, readSpeechUsageRow(t, ctx, db, id).UnknownCostFlaggedAt)
	}
}

func speechUsageWithGeneration(t *testing.T, ctx context.Context, s *session.Store, db *dbtest.Postgres, sessionID uuid.UUID, payer session.Subject, direction session.SpeechDirection, model string, at time.Time, gen *string, cost *float64) uuid.UUID {
	t.Helper()
	id, err := s.Speech().BeginRequest(ctx, sessionID, payer, direction, model)
	require.NoError(t, err)
	require.NoError(t, s.Speech().SettleRequest(ctx, id, gen, cost))
	_, err = db.Pool.Exec(ctx, `UPDATE speech_usage SET requested_at = $2 WHERE id = $1`, id, at)
	require.NoError(t, err)
	return id
}

func TestSpeechUsage_ListUnknownCostsPagesFilteredRowsIgnoringVisibility(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	public := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, public, "speech-agent-list-unknown")
	private := newPrivateSessionRow(t, ctx, s, privateStarter, privateOwner, true, nil)
	assignNewAgent(t, ctx, s, private, "speech-agent-list-unknown-private")
	payer := speechUsagePayer()

	base := speechUsageAt(2026, 1, 5, 0, 0)
	genPrivate := "gen-private-unknown"
	genA := "gen-a-unknown"
	genB := "gen-b-unknown"
	genC := "gen-c-unknown"
	genD := "gen-d-unknown"
	genEmpty := ""
	genKnown := "gen-known-cost"
	zero := 0.0
	known := 0.25

	// Included: NULL cost with a non-empty generation id, in (requested_at, id) order.
	privID := speechUsageWithGeneration(t, ctx, s, db, private.SessionID, payer, session.SpeechToText, "stt-model", base.Add(0), &genPrivate, nil)
	aID := speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", base.Add(time.Minute), &genA, nil)
	bID := speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.TextToSpeech, "tts-model", base.Add(2*time.Minute), &genB, nil)
	cID := speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.TextToSpeech, "tts-model", base.Add(2*time.Minute), &genC, nil)
	dID := speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", base.Add(3*time.Minute), &genD, nil)
	// Excluded: no generation id, empty generation id, or a known cost (including 0).
	speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", base.Add(4*time.Minute), nil, nil)
	speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", base.Add(5*time.Minute), &genEmpty, nil)
	speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.TextToSpeech, "tts-model", base.Add(6*time.Minute), &genKnown, &zero)
	speechUsageWithGeneration(t, ctx, s, db, public.SessionID, payer, session.SpeechToText, "stt-model", base.Add(7*time.Minute), &genKnown, &known)

	// A flagged row is still unknown-cost and must still be listed.
	_, err := db.Pool.Exec(ctx, `UPDATE speech_usage SET unknown_cost_flagged_at = NOW() WHERE id = $1`, aID)
	require.NoError(t, err)

	type wantRow struct {
		id uuid.UUID
		at time.Time
	}
	expected := []wantRow{
		{privID, base},
		{aID, base.Add(time.Minute)},
		{bID, base.Add(2 * time.Minute)},
		{cID, base.Add(2 * time.Minute)},
		{dID, base.Add(3 * time.Minute)},
	}
	sort.Slice(expected, func(i, j int) bool {
		if expected[i].at.Equal(expected[j].at) {
			return bytes.Compare(expected[i].id[:], expected[j].id[:]) < 0
		}
		return expected[i].at.Before(expected[j].at)
	})
	wantIDs := make([]uuid.UUID, len(expected))
	for i := range expected {
		wantIDs[i] = expected[i].id
	}

	var got []uuid.UUID
	var cursor *session.SpeechUsageCursor
	pages := 0
	for {
		page, err := s.Speech().ListUnknownCosts(ctx, cursor, 2)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		pages++
		require.LessOrEqual(t, len(page), 2, "a page must not exceed the requested limit")
		for _, row := range page {
			got = append(got, row.ID)
			assert.Nil(t, row.CostUSD, "only NULL-cost rows are listed")
			require.NotNil(t, row.GenerationID)
			assert.NotEmpty(t, *row.GenerationID)
			assert.False(t, row.RequestedAt.IsZero())
		}
		last := page[len(page)-1]
		cursor = &session.SpeechUsageCursor{RequestedAt: last.RequestedAt, ID: last.ID}
	}
	assert.Equal(t, 3, pages, "5 rows at limit 2 must take 3 pages")
	assert.Equal(t, wantIDs, got, "rows must be listed once each in (requested_at, id) order, ignoring session visibility")

	all, err := s.Speech().ListUnknownCosts(ctx, nil, 0)
	require.NoError(t, err)
	require.Len(t, all, len(wantIDs), "limit 0 returns every matching row")
	for i, row := range all {
		assert.Equal(t, wantIDs[i], row.ID)
	}

	after := &session.SpeechUsageCursor{RequestedAt: expected[1].at, ID: expected[1].id}
	rest, err := s.Speech().ListUnknownCosts(ctx, after, 10)
	require.NoError(t, err)
	gotRest := make([]uuid.UUID, len(rest))
	for i, row := range rest {
		gotRest[i] = row.ID
	}
	assert.Equal(t, wantIDs[2:], gotRest, "a cursor starts strictly after the given row")

	privRow := all[0]
	assert.Equal(t, privID, privRow.ID)
	assert.Equal(t, private.SessionID, privRow.SessionID, "a private session's unknown-cost row must still be listed")
	assert.Equal(t, session.SpeechToText, privRow.Direction)
	assert.Equal(t, "stt-model", privRow.Model)
	require.NotNil(t, privRow.GenerationID)
	assert.Equal(t, genPrivate, *privRow.GenerationID)
}
