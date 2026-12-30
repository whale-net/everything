package components

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

// TestTimeSeriesDataWireKeys pins the JSON keys the chart's client script reads.
func TestTimeSeriesDataWireKeys(t *testing.T) {
	data := TimeSeriesData{
		From:     100,
		To:       200,
		TimeZone: "UTC",
		Series: []TimeSeries{{
			Label:  "s",
			Unit:   "C",
			Points: []TimeSeriesPoint{{T: 150, V: 1.5, Min: 1, Max: 2, Count: 3, GapBefore: true}},
		}},
		Notices: []string{},
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out := string(raw)
	for _, key := range []string{`"from":100`, `"to":200`, `"time_zone":"UTC"`, `"bucketed":false`,
		`"label":"s"`, `"unit":"C"`, `"gap_before":true`, `"count":3`, `"min":1`, `"max":2`, `"notices":[]`} {
		if !strings.Contains(out, key) {
			t.Errorf("marshalled data missing %s: %s", key, out)
		}
	}
}

var timeSeriesChartDataAttr = regexp.MustCompile(`data-initial="([^"]*)"`)

// renderTimeSeriesChartForTest renders the component to an HTML string.
func renderTimeSeriesChartForTest(t *testing.T, id string, data TimeSeriesData, dataURL string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := TimeSeriesChart(id, data, dataURL).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

// TestTimeSeriesChartEmbedsDataRoundTrip checks the initial JSON survives the
// HTML attribute encoding and decodes back to the same data.
func TestTimeSeriesChartEmbedsDataRoundTrip(t *testing.T) {
	want := TimeSeriesData{
		From:     1000,
		To:       2000,
		TimeZone: "America/New_York",
		Bucketed: true,
		Series: []TimeSeries{{
			Label: "Trace \"A\"",
			Unit:  "C",
			Points: []TimeSeriesPoint{
				{T: 1100, V: 2.5, Min: 1, Max: 4, Count: 6},
				{T: 1500, V: 3, Min: 3, Max: 3, Count: 1, GapBefore: true},
			},
		}},
		Notices: []string{"Coverage note."},
	}
	out := renderTimeSeriesChartForTest(t, "chart-rt", want, "/data")

	m := timeSeriesChartDataAttr.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no data-initial attribute in output: %s", out)
	}
	var got TimeSeriesData
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &got); err != nil {
		t.Fatalf("embedded JSON does not decode: %v", err)
	}
	if got.From != want.From || got.To != want.To || got.TimeZone != want.TimeZone || !got.Bucketed {
		t.Errorf("header fields changed: got %+v", got)
	}
	if len(got.Series) != 1 || got.Series[0].Label != want.Series[0].Label {
		t.Fatalf("series changed: got %+v", got.Series)
	}
	if !got.Series[0].Points[1].GapBefore || got.Series[0].Points[1].Count != 1 {
		t.Errorf("point fields changed: got %+v", got.Series[0].Points)
	}
}

// TestTimeSeriesChartRendersNotices checks notices render as status text above the plot.
func TestTimeSeriesChartRendersNotices(t *testing.T) {
	data := TimeSeriesData{
		TimeZone: "UTC",
		Series:   []TimeSeries{{Label: "x", Points: []TimeSeriesPoint{{T: 1, V: 1, Min: 1, Max: 1, Count: 1}}}},
		Notices:  []string{"First notice text.", "Second notice text."},
	}
	out := renderTimeSeriesChartForTest(t, "chart-notice", data, "/data")
	for _, want := range []string{"First notice text.", "Second notice text."} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing notice %q", want)
		}
	}
	if strings.Index(out, "First notice text.") > strings.Index(out, "<canvas") {
		t.Error("notices must render above the canvas")
	}
}

// TestTimeSeriesChartEmptyState checks an empty render shows the empty message
// and carries no LeafLab vocabulary.
func TestTimeSeriesChartEmptyState(t *testing.T) {
	out := renderTimeSeriesChartForTest(t, "chart-empty", TimeSeriesData{TimeZone: "UTC"}, "/data")
	if !strings.Contains(out, "No data in this range.") {
		t.Errorf("empty render missing empty-state message: %s", out)
	}
	lower := strings.ToLower(out)
	for _, word := range []string{"sensor", "board", "reading", "region"} {
		if strings.Contains(lower, word) {
			t.Errorf("empty render contains LeafLab word %q", word)
		}
	}
}

// TestTimeSeriesChartHidesEmptyMessageWithPoints checks the empty message is hidden when a series has points.
func TestTimeSeriesChartHidesEmptyMessageWithPoints(t *testing.T) {
	data := TimeSeriesData{
		TimeZone: "UTC",
		Series:   []TimeSeries{{Label: "x", Points: []TimeSeriesPoint{{T: 1, V: 1, Min: 1, Max: 1, Count: 1}}}},
	}
	out := renderTimeSeriesChartForTest(t, "chart-hidden", data, "/data")
	start := strings.Index(out, `class="timeseries-chart-empty`)
	if start < 0 {
		t.Fatalf("empty message element missing")
	}
	tag := out[start:]
	tag = tag[:strings.Index(tag, ">")]
	if !strings.Contains(tag, " hidden") {
		t.Errorf("empty message should be hidden when points exist, tag: %s", tag)
	}
}

// TestTimeSeriesChartScopesIDs checks two charts on one page get distinct, id-scoped canvases.
func TestTimeSeriesChartScopesIDs(t *testing.T) {
	var buf bytes.Buffer
	page := templ.Join(
		TimeSeriesChart("chart-a", TimeSeriesData{TimeZone: "UTC"}, "/a"),
		TimeSeriesChart("chart-b", TimeSeriesData{TimeZone: "UTC"}, "/b"),
	)
	if err := page.Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	out := buf.String()
	for _, want := range []string{`id="chart-a-canvas"`, `id="chart-b-canvas"`, `id="chart-a"`, `id="chart-b"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %s", want)
		}
	}
}

// TestTimeSeriesChartTooltipShowsSummaryForEveryBucket checks a bucketed point
// shows avg, min, max and count even when its count is 1.
func TestTimeSeriesChartTooltipShowsSummaryForEveryBucket(t *testing.T) {
	out := renderTimeSeriesChartForTest(t, "chart-tip", TimeSeriesData{TimeZone: "UTC", Bucketed: true}, "/data")
	if regexp.MustCompile(`p\.count\s*!==\s*1`).MatchString(out) {
		t.Error("tooltip must not hide the summary for count-1 buckets")
	}
	if !regexp.MustCompile(`data\.bucketed\s*\?\s*h\.series\.label`).MatchString(out) {
		t.Error("tooltip must choose the summary form from data.bucketed alone")
	}
}

// TestTimeSeriesChartScriptContract checks the client script keeps the gap
// break, the rangeselect event, the public refresh hook, and no polling.
func TestTimeSeriesChartScriptContract(t *testing.T) {
	out := renderTimeSeriesChartForTest(t, "chart-script", TimeSeriesData{TimeZone: "UTC"}, "/data")
	for _, want := range []string{"p.gap_before", "'rangeselect'", "root.refresh = async function", "document.currentScript"} {
		if !strings.Contains(out, want) {
			t.Errorf("script missing %q", want)
		}
	}
	for _, banned := range []string{"setInterval", "setTimeout"} {
		if strings.Contains(out, banned) {
			t.Errorf("script must not poll, found %q", banned)
		}
	}
}

func TestTimeSeriesIsAverageWireAndStyle(t *testing.T) {
	plain, err := json.Marshal(TimeSeries{Label: "s1", Unit: "C"})
	if err != nil {
		t.Fatalf("marshal plain: %v", err)
	}
	if strings.Contains(string(plain), "is_average") {
		t.Errorf("expected is_average omitted when false, got %s", plain)
	}

	avg, err := json.Marshal(TimeSeries{Label: "avg", Unit: "C", IsAverage: true})
	if err != nil {
		t.Fatalf("marshal avg: %v", err)
	}
	if !strings.Contains(string(avg), `"is_average":true`) {
		t.Errorf("expected is_average:true when set, got %s", avg)
	}

	out := renderTimeSeriesChartForTest(t, "chart-avg", TimeSeriesData{
		TimeZone: "UTC",
		Series: []TimeSeries{
			{Label: "avg", Unit: "C", IsAverage: true, Points: []TimeSeriesPoint{{T: 1, V: 2, Min: 2, Max: 2, Count: 1}}},
			{Label: "s1", Unit: "C", Points: []TimeSeriesPoint{{T: 1, V: 1, Min: 1, Max: 1, Count: 1}}},
		},
	}, "/data")
	for _, want := range []string{"is_average", "setLineDash", "lineWidth = 2.5", "(avg)", "members.sort"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered chart missing average-series support %q", want)
		}
	}
}
