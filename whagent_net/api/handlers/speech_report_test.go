package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

type fakeSpeechReportStore struct {
	session.SpeechUsageStore

	report    session.SpeechUsageReport
	reportErr error
	stale     int64
	staleErr  error

	gotPeriod    session.UsagePeriod
	gotVis       session.SessionVisibility
	gotOlderThan time.Duration
	reportCalls  int
	staleCalls   int
}

func (f *fakeSpeechReportStore) SpeechReport(_ context.Context, period session.UsagePeriod, vis session.SessionVisibility) (session.SpeechUsageReport, error) {
	f.reportCalls++
	f.gotPeriod = period
	f.gotVis = vis
	return f.report, f.reportErr
}

func (f *fakeSpeechReportStore) CountStaleUnknown(_ context.Context, vis session.SessionVisibility, olderThan time.Duration) (int64, error) {
	f.staleCalls++
	f.gotVis = vis
	f.gotOlderThan = olderThan
	return f.stale, f.staleErr
}

func speechReportCostPtr(v float64) *float64 { return &v }

func TestGetSpeechReport_MapsPeriodRowsTotalsAndStaleCount(t *testing.T) {
	fake := &fakeSpeechReportStore{
		report: session.SpeechUsageReport{
			Rows: []session.SpeechUsageReportRow{
				{PeriodStart: "2026-01-04", Direction: session.SpeechToText, Requests: 3, UnknownCostRequests: 1, KnownCostUSD: speechReportCostPtr(0.25)},
				{PeriodStart: "2026-01-04", Direction: session.TextToSpeech, Requests: 1, UnknownCostRequests: 1},
			},
			Totals: []session.SpeechUsageReportRow{
				{Direction: session.SpeechToText, Requests: 3, UnknownCostRequests: 1, KnownCostUSD: speechReportCostPtr(0.25)},
				{Direction: session.TextToSpeech, Requests: 1, UnknownCostRequests: 1},
			},
		},
		stale: 2,
	}
	srv := &SessionServer{speechStore: fake}

	resp, err := srv.GetSpeechReport(context.Background(), &pb.GetSpeechReportRequest{
		Period: pb.UsagePeriod_USAGE_PERIOD_WEEK,
	})
	require.NoError(t, err)

	assert.Equal(t, session.UsagePeriodWeek, fake.gotPeriod)
	assert.Equal(t, 24*time.Hour, fake.gotOlderThan)
	assert.Equal(t, session.SessionVisibility{}, fake.gotVis, "missing claims must fail closed")
	assert.Equal(t, int64(2), resp.GetStaleUnknownCount())

	require.Len(t, resp.GetRows(), 2)
	stt := resp.GetRows()[0]
	assert.Equal(t, "2026-01-04", stt.GetPeriodStart())
	assert.Equal(t, pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, stt.GetDirection())
	assert.Equal(t, int64(3), stt.GetRequests())
	assert.Equal(t, int64(1), stt.GetUnknownCostRequests())
	require.NotNil(t, stt.KnownCostUsd)
	assert.InDelta(t, 0.25, *stt.KnownCostUsd, 1e-9)

	tts := resp.GetRows()[1]
	assert.Equal(t, pb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH, tts.GetDirection())
	assert.Nil(t, tts.KnownCostUsd)

	require.Len(t, resp.GetTotals(), 2)
	assert.Equal(t, pb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, resp.GetTotals()[0].GetDirection())
	require.NotNil(t, resp.GetTotals()[0].KnownCostUsd)
	assert.InDelta(t, 0.25, *resp.GetTotals()[0].KnownCostUsd, 1e-9)
}

func TestGetSpeechReport_InvalidPeriodAndUnconfiguredStore(t *testing.T) {
	fake := &fakeSpeechReportStore{}
	srv := &SessionServer{speechStore: fake}

	_, err := srv.GetSpeechReport(context.Background(), &pb.GetSpeechReportRequest{Period: pb.UsagePeriod(99)})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Zero(t, fake.reportCalls)

	_, err = (&SessionServer{}).GetSpeechReport(context.Background(), &pb.GetSpeechReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_DAY})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestGetSpeechReport_StoreErrorsAreInternal(t *testing.T) {
	srv := &SessionServer{speechStore: &fakeSpeechReportStore{reportErr: errors.New("boom")}}
	_, err := srv.GetSpeechReport(context.Background(), &pb.GetSpeechReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_DAY})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))

	srv = &SessionServer{speechStore: &fakeSpeechReportStore{staleErr: errors.New("boom")}}
	_, err = srv.GetSpeechReport(context.Background(), &pb.GetSpeechReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_DAY})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
}
