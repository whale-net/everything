package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

type fakeUsageReportServer struct {
	whagentpb.UnimplementedSessionServiceServer

	resp     *whagentpb.GetUsageReportResponse
	lastReq  *whagentpb.GetUsageReportRequest
	usageErr error

	speechResp    *whagentpb.GetSpeechReportResponse
	speechErr     error
	lastSpeechReq *whagentpb.GetSpeechReportRequest
}

func (f *fakeUsageReportServer) GetUsageReport(ctx context.Context, req *whagentpb.GetUsageReportRequest) (*whagentpb.GetUsageReportResponse, error) {
	f.lastReq = req
	if f.usageErr != nil {
		return nil, f.usageErr
	}
	if f.resp == nil {
		return &whagentpb.GetUsageReportResponse{Total: &whagentpb.UsageTotals{}}, nil
	}
	return f.resp, nil
}

func (f *fakeUsageReportServer) GetSpeechReport(ctx context.Context, req *whagentpb.GetSpeechReportRequest) (*whagentpb.GetSpeechReportResponse, error) {
	f.lastSpeechReq = req
	if f.speechErr != nil {
		return nil, f.speechErr
	}
	if f.speechResp == nil {
		return &whagentpb.GetSpeechReportResponse{}, nil
	}
	return f.speechResp, nil
}

func uiSpeechCostPtr(v float64) *float64 { return &v }

func renderCost(t *testing.T, server *fakeUsageReportServer, query string, hx bool) *httptest.ResponseRecorder {
	t.Helper()
	app := &App{auth: devModeAuthenticator(t), session: newBufconnUISessionClient(t, server)}
	wrapped := app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleCost))
	target := "/cost"
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	wrapped(w, req)
	return w
}

func TestHandleCost_QueryMapsToRequest(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		period  whagentpb.UsagePeriod
		byAgent bool
		byModel bool
	}{
		{"defaults: day, by agent", "", whagentpb.UsagePeriod_USAGE_PERIOD_DAY, true, false},
		{"period absent, model only keeps agent default", "model=1", whagentpb.UsagePeriod_USAGE_PERIOD_DAY, true, true},
		{"unchecked agent toggle stays off when period submitted", "period=week", whagentpb.UsagePeriod_USAGE_PERIOD_WEEK, false, false},
		{"week with agent and model", "period=week&agent=1&model=1", whagentpb.UsagePeriod_USAGE_PERIOD_WEEK, true, true},
		{"month by model only", "period=month&model=1", whagentpb.UsagePeriod_USAGE_PERIOD_MONTH, false, true},
		{"all time", "period=all&agent=1", whagentpb.UsagePeriod_USAGE_PERIOD_ALL_TIME, true, false},
		{"none", "period=none", whagentpb.UsagePeriod_USAGE_PERIOD_NONE, false, false},
		{"invalid period falls back to day", "period=bogus&agent=1", whagentpb.UsagePeriod_USAGE_PERIOD_DAY, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := &fakeUsageReportServer{}
			w := renderCost(t, server, tc.query, true)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NotNil(t, server.lastReq)
			require.Equal(t, tc.period, server.lastReq.GetPeriod())
			require.Equal(t, tc.byAgent, server.lastReq.GetByAgent())
			require.Equal(t, tc.byModel, server.lastReq.GetByModel())
		})
	}
}

func TestHandleCost_FragmentVsFullPage(t *testing.T) {
	server := &fakeUsageReportServer{}
	frag := renderCost(t, server, "", true).Body.String()
	require.NotContains(t, frag, "<html")
	require.NotContains(t, frag, `hx-get="/cost"`)

	full := renderCost(t, server, "", false).Body.String()
	require.Contains(t, full, `hx-get="/cost"`)
	require.Contains(t, full, `id="cost-table"`)
}

func TestHandleCost_EstimatedBadgeAndEmptyState(t *testing.T) {
	server := &fakeUsageReportServer{resp: &whagentpb.GetUsageReportResponse{
		Rows: []*whagentpb.UsageRow{
			{PeriodStart: "2024-01-03", AgentId: "a1", PromptTokens: 10, CompletionTokens: 5, Turns: 1, CostUsd: 0.5, CostIncludesEstimate: true},
			{PeriodStart: "2024-01-04", AgentId: "a2", PromptTokens: 1, CompletionTokens: 1, Turns: 1, CostUsd: 0.25},
		},
		Total: &whagentpb.UsageTotals{PromptTokens: 11, CompletionTokens: 6, Turns: 2, CostUsd: 0.75, CostIncludesEstimate: true},
	}}
	body := renderCost(t, server, "period=day&agent=1", true).Body.String()
	require.Equal(t, 2, strings.Count(body, ">estimated<"), "badge on the estimated row and the total only")
	require.Contains(t, body, "2024-01-03")
	require.Contains(t, body, "$0.7500")

	empty := renderCost(t, &fakeUsageReportServer{}, "", true).Body.String()
	require.Contains(t, empty, "No usage recorded")
	require.NotContains(t, empty, "<table")
}

func TestFormatPeriodLabel(t *testing.T) {
	require.Equal(t, "2024-01-03", formatPeriodLabel("day", "2024-01-03"))
	require.Equal(t, "2024-W01", formatPeriodLabel("week", "2024-01-01"))
	require.Equal(t, "2020-W53", formatPeriodLabel("week", "2021-01-03"))
	require.Equal(t, "2024-02", formatPeriodLabel("month", "2024-02-01"))
	require.Equal(t, "All time", formatPeriodLabel("all", ""))
	require.Equal(t, "", formatPeriodLabel("none", ""))
	require.Equal(t, "garbage", formatPeriodLabel("week", "garbage"))
}

func sampleCostUsageResp() *whagentpb.GetUsageReportResponse {
	return &whagentpb.GetUsageReportResponse{
		Rows: []*whagentpb.UsageRow{
			{PeriodStart: "2024-01-03", AgentId: "a1", PromptTokens: 10, CompletionTokens: 5, Turns: 1, CostUsd: 0.75},
		},
		Total: &whagentpb.UsageTotals{PromptTokens: 10, CompletionTokens: 5, Turns: 1, CostUsd: 0.75},
	}
}

func sampleSpeechResp() *whagentpb.GetSpeechReportResponse {
	return &whagentpb.GetSpeechReportResponse{
		Rows: []*whagentpb.SpeechUsageRow{
			{PeriodStart: "2024-01-03", Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, KnownCostUsd: uiSpeechCostPtr(0.25), Requests: 2, UnknownCostRequests: 1},
			{PeriodStart: "2024-01-03", Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH, KnownCostUsd: uiSpeechCostPtr(1.5), Requests: 1},
			{PeriodStart: "2024-01-04", Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, Requests: 1, UnknownCostRequests: 1},
		},
		Totals: []*whagentpb.SpeechUsageRow{
			{Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, KnownCostUsd: uiSpeechCostPtr(0.25), Requests: 3, UnknownCostRequests: 2},
			{Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_TEXT_TO_SPEECH, KnownCostUsd: uiSpeechCostPtr(1.5), Requests: 1},
		},
		StaleUnknownCount: 2,
	}
}

func speechSection(body string) string {
	idx := strings.Index(body, ">Speech<")
	if idx < 0 {
		return ""
	}
	return body[idx:]
}

func TestHandleCost_SpeechSectionRowsWarningInFragmentAndFullPage(t *testing.T) {
	server := &fakeUsageReportServer{resp: sampleCostUsageResp(), speechResp: sampleSpeechResp()}

	for _, hx := range []bool{true, false} {
		body := renderCost(t, server, "period=day&agent=1", hx).Body.String()
		require.Contains(t, body, ">Speech<")
		require.Contains(t, body, "alert-warning")
		require.Contains(t, body, "2 speech requests still have no cost after a day.")
		require.Contains(t, body, "2024-01-03")
		require.Contains(t, body, "2024-01-04")
		require.Contains(t, body, "$0.2500")
		require.Contains(t, body, "$1.5000")
		require.Contains(t, body, "$0.7500", "model table amount still renders")
		require.Contains(t, body, "2 unknown")
		require.Contains(t, body, "unknown")
		require.NotContains(t, body, "$1.7500", "speech directions must not be summed together")
		if hx {
			require.NotContains(t, body, "<html")
		} else {
			require.Contains(t, body, "<html")
		}
	}
}

func TestHandleCost_SpeechPeriodMappingAndToggleIndependence(t *testing.T) {
	cases := []struct {
		period string
		want   whagentpb.UsagePeriod
	}{
		{"", whagentpb.UsagePeriod_USAGE_PERIOD_DAY},
		{"day", whagentpb.UsagePeriod_USAGE_PERIOD_DAY},
		{"week", whagentpb.UsagePeriod_USAGE_PERIOD_WEEK},
		{"month", whagentpb.UsagePeriod_USAGE_PERIOD_MONTH},
		{"all", whagentpb.UsagePeriod_USAGE_PERIOD_ALL_TIME},
		{"none", whagentpb.UsagePeriod_USAGE_PERIOD_NONE},
	}
	for _, tc := range cases {
		server := &fakeUsageReportServer{}
		query := ""
		if tc.period != "" {
			query = "period=" + tc.period
		}
		_ = renderCost(t, server, query, true)
		require.NotNil(t, server.lastSpeechReq)
		require.Equal(t, tc.want, server.lastSpeechReq.GetPeriod(), "period %q", tc.period)
	}

	agentServer := &fakeUsageReportServer{resp: sampleCostUsageResp(), speechResp: sampleSpeechResp()}
	byAgent := speechSection(renderCost(t, agentServer, "period=day&agent=1", true).Body.String())
	modelServer := &fakeUsageReportServer{resp: sampleCostUsageResp(), speechResp: sampleSpeechResp()}
	byModel := speechSection(renderCost(t, modelServer, "period=day&model=1", true).Body.String())
	require.NotEmpty(t, byAgent)
	require.Equal(t, byAgent, byModel, "agent/model toggles must not change the speech section")
}

func TestHandleCost_SpeechUnknownOnlyEmptyAndWarningWithoutRows(t *testing.T) {
	unknownOnly := &fakeUsageReportServer{speechResp: &whagentpb.GetSpeechReportResponse{
		Rows: []*whagentpb.SpeechUsageRow{
			{PeriodStart: "2024-01-03", Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, Requests: 2, UnknownCostRequests: 2},
		},
		Totals: []*whagentpb.SpeechUsageRow{
			{Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, Requests: 2, UnknownCostRequests: 2},
		},
	}}
	body := renderCost(t, unknownOnly, "period=day", true).Body.String()
	require.Contains(t, body, "unknown")
	require.Contains(t, body, "2 unknown")
	require.NotContains(t, body, "$0.0000")

	emptyWithWarning := &fakeUsageReportServer{speechResp: &whagentpb.GetSpeechReportResponse{StaleUnknownCount: 3}}
	body = renderCost(t, emptyWithWarning, "period=all", true).Body.String()
	require.Contains(t, body, "No speech recorded for this view.")
	require.Contains(t, body, "alert-warning")
	require.Contains(t, body, "3 speech requests still have no cost after a day.")
	require.NotContains(t, body, "$0.0000")

	emptyNoWarning := &fakeUsageReportServer{speechResp: &whagentpb.GetSpeechReportResponse{}}
	body = renderCost(t, emptyNoWarning, "period=all", true).Body.String()
	require.Contains(t, body, "No speech recorded for this view.")
	require.NotContains(t, body, "alert-warning")
}

func TestHandleCost_SpeechFailureKeepsModelTable(t *testing.T) {
	server := &fakeUsageReportServer{resp: sampleCostUsageResp(), speechErr: errors.New("speech down")}
	for _, hx := range []bool{true, false} {
		body := renderCost(t, server, "period=day", hx).Body.String()
		require.Contains(t, body, "$0.7500", "model table still renders when only speech fails")
		require.Contains(t, body, "Speech usage is unavailable")
		require.NotContains(t, body, "No speech recorded for this view.")
	}
}

func TestHandleCost_ModelFailureStillRendersSpeech(t *testing.T) {
	server := &fakeUsageReportServer{usageErr: errors.New("usage down"), speechResp: sampleSpeechResp()}
	body := renderCost(t, server, "period=day", true).Body.String()
	require.Contains(t, body, "the whagent-net api is unavailable")
	require.Contains(t, body, ">Speech<")
	require.Contains(t, body, "$1.5000")
	require.Contains(t, body, "2 speech requests still have no cost after a day.")
}

func TestHandleCost_SpeechNeverAddedToModelTotal(t *testing.T) {
	usageResp := sampleCostUsageResp()
	speechResp := &whagentpb.GetSpeechReportResponse{
		Rows: []*whagentpb.SpeechUsageRow{
			{PeriodStart: "2024-01-03", Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, KnownCostUsd: uiSpeechCostPtr(100.0), Requests: 1},
		},
		Totals: []*whagentpb.SpeechUsageRow{
			{Direction: whagentpb.SpeechDirection_SPEECH_DIRECTION_SPEECH_TO_TEXT, KnownCostUsd: uiSpeechCostPtr(100.0), Requests: 1},
		},
	}
	server := &fakeUsageReportServer{resp: usageResp, speechResp: speechResp}
	body := renderCost(t, server, "period=day", true).Body.String()
	require.Contains(t, body, "$0.7500")
	require.Contains(t, body, "$100.0000")
	require.NotContains(t, body, "$100.7500")
}
