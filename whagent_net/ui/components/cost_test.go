package components

import (
	"context"
	"strings"
	"testing"
)

func renderCostPage(t *testing.T, data CostPageData) string {
	t.Helper()
	var buf strings.Builder
	if err := Cost(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("Cost render failed: %v", err)
	}
	return buf.String()
}

func TestCost_RendersControlsRowsAndTotal(t *testing.T) {
	out := renderCostPage(t, CostPageData{
		Filters: CostFilters{Period: "week", ByAgent: true},
		Rows:    []CostRowView{{PeriodLabel: "2024-W01", Agent: "a1", Turns: 3, CostUSD: 1.5, Estimated: true}},
		Total:   CostRowView{Turns: 3, CostUSD: 1.5},
	})
	for _, want := range []string{"Cost (UTC)", `hx-push-url="true"`, `<option value="week" selected`, "2024-W01", "$1.5000", "Total"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in output", want)
		}
	}
	if strings.Count(out, ">estimated<") != 1 {
		t.Errorf("want exactly one estimated badge (row only, total not estimated)")
	}
	if !strings.Contains(out, `name="agent" value="1" class="toggle toggle-sm" checked`) {
		t.Errorf("agent toggle should be checked")
	}
	if strings.Contains(out, `name="model" value="1" class="toggle toggle-sm" checked`) {
		t.Errorf("model toggle should be unchecked")
	}
}

func TestCostTable_EmptyAndError(t *testing.T) {
	var buf strings.Builder
	if err := CostTable(CostPageData{}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "No usage recorded") || strings.Contains(buf.String(), "<table") {
		t.Errorf("empty state wrong: %s", buf.String())
	}
	buf.Reset()
	if err := CostTable(CostPageData{FetchError: "boom"}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "boom") {
		t.Errorf("error not shown")
	}
}

func compSpeechCostPtr(v float64) *float64 { return &v }

func TestCostTable_SpeechSectionFormatsUnknownAndWarning(t *testing.T) {
	var buf strings.Builder
	data := CostPageData{
		SpeechRows: []SpeechUsageRowView{
			{
				PeriodLabel:  "2024-01-03",
				SpeechToText: SpeechAmountView{Requests: 2, UnknownRequests: 1, KnownCostUSD: compSpeechCostPtr(0.25)},
				TextToSpeech: SpeechAmountView{Requests: 1, KnownCostUSD: compSpeechCostPtr(0.0000033)},
			},
			{
				PeriodLabel:  "2024-01-04",
				SpeechToText: SpeechAmountView{Requests: 2, UnknownRequests: 2},
			},
		},
		SpeechTotal: SpeechUsageRowView{
			SpeechToText: SpeechAmountView{Requests: 4, UnknownRequests: 3, KnownCostUSD: compSpeechCostPtr(0.25)},
			TextToSpeech: SpeechAmountView{Requests: 1, KnownCostUSD: compSpeechCostPtr(0.0000033)},
		},
		SpeechStaleUnknown: 1,
	}
	if err := CostTable(data).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		">Speech<", "$0.2500", "unknown", "1 unknown", "2 unknown", "3 unknown",
		"&lt;$0.0001", "alert alert-warning", "1 speech request still has no cost after a day.", "\u2014",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in speech section", want)
		}
	}
	if strings.Contains(out, "$0.0000") {
		t.Errorf("known speech amounts must never render as $0.0000")
	}
	if strings.Count(out, "&lt;$0.0001") != 2 {
		t.Errorf("want <$0.0001 on both the row and the total, got %d", strings.Count(out, "&lt;$0.0001"))
	}
}

func TestCostTable_ModelEmptyDoesNotHideSpeech(t *testing.T) {
	var buf strings.Builder
	data := CostPageData{
		SpeechRows: []SpeechUsageRowView{{
			PeriodLabel:  "2024-01-03",
			SpeechToText: SpeechAmountView{Requests: 1, KnownCostUSD: compSpeechCostPtr(3.5)},
		}},
	}
	if err := CostTable(data).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"No usage recorded for this view.", ">Speech<", "$3.5000", "<table"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out, "alert-warning") {
		t.Errorf("no stale warning expected when count is zero")
	}
}

func TestCostTable_SpeechEmptyStateAndWarningWithoutRows(t *testing.T) {
	var buf strings.Builder
	data := CostPageData{
		Rows:               []CostRowView{{PeriodLabel: "2024-01-03", Agent: "a1", CostUSD: 1.0}},
		Total:              CostRowView{CostUSD: 1.0},
		SpeechStaleUnknown: 3,
	}
	if err := CostTable(data).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"No speech recorded for this view.", "alert alert-warning",
		"3 speech requests still have no cost after a day.", "$1.0000",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(out, "<table") != 1 {
		t.Errorf("want only the model table when speech is empty, got %d tables", strings.Count(out, "<table"))
	}
	if strings.Contains(out, "$0.0000") {
		t.Errorf("empty speech state must not show $0")
	}
}

func TestCostTable_SeparateModelAndSpeechTotals(t *testing.T) {
	var buf strings.Builder
	data := CostPageData{
		Rows:  []CostRowView{{PeriodLabel: "2024-01-03", Agent: "a1", CostUSD: 1.0}},
		Total: CostRowView{CostUSD: 1.0},
		SpeechRows: []SpeechUsageRowView{{
			PeriodLabel:  "2024-01-03",
			SpeechToText: SpeechAmountView{Requests: 1, KnownCostUSD: compSpeechCostPtr(100.0)},
		}},
		SpeechTotal: SpeechUsageRowView{SpeechToText: SpeechAmountView{Requests: 1, KnownCostUSD: compSpeechCostPtr(100.0)}},
	}
	if err := CostTable(data).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "$1.0000") || !strings.Contains(out, "$100.0000") {
		t.Errorf("model and speech totals must both render")
	}
	if strings.Contains(out, "$101.0000") {
		t.Errorf("speech must never be added to the model total")
	}
	if strings.Count(out, "<table") != 2 {
		t.Errorf("want separate model and speech tables, got %d", strings.Count(out, "<table"))
	}
}

func TestSpeechFormattingHelpers(t *testing.T) {
	if got := staleSpeechWarning(1); got != "1 speech request still has no cost after a day." {
		t.Errorf("singular warning wrong: %q", got)
	}
	if got := staleSpeechWarning(3); got != "3 speech requests still have no cost after a day." {
		t.Errorf("plural warning wrong: %q", got)
	}
	for in, want := range map[float64]string{
		0:         "<$0.0001",
		0.0000033: "<$0.0001",
		0.0001:    "$0.0001",
		1.23456:   "$1.2346",
	} {
		if got := formatSpeechAmount(in); got != want {
			t.Errorf("formatSpeechAmount(%v) = %q, want %q", in, got, want)
		}
	}
}
