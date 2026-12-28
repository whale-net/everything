package pages

import (
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/ui/components"
)

func TestSensorHistory_RendersTimeSeriesChartAndNotices(t *testing.T) {
	chartData := components.TimeSeriesData{
		From:     1700000000,
		To:       1700086400,
		TimeZone: "UTC",
		Bucketed: true,
		Series: []components.TimeSeries{{
			Label: "Soil Moisture",
			Unit:  "%",
			Points: []components.TimeSeriesPoint{
				{T: 1700003600, V: 42.5, Min: 40, Max: 45, Count: 5},
			},
		}},
		Notices: []string{
			"7 readings in this range were marked invalid and left out.",
			"Bucketed into 15 minutes averages; shaded band shows lowest and highest.",
		},
	}
	body := renderPage(t, SensorHistory(layoutData(), 3, "leaflab-aaaaaaaaaaaa", 1, "Soil Moisture", chartData, nil))

	for _, want := range []string{
		`id="sensor-history-chart-1"`,
		`data-url="/sensors/1/history/data"`,
		"7 readings in this range were marked invalid and left out.",
		"Bucketed into 15 minutes averages; shaded band shows lowest and highest.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered output, got %q", want, body)
		}
	}
}

func TestSensorHistory_EmptyRange_RendersEmptyIndicator(t *testing.T) {
	chartData := components.TimeSeriesData{From: 1700000000, To: 1700086400, TimeZone: "UTC"}
	body := renderPage(t, SensorHistory(layoutData(), 3, "leaflab-aaaaaaaaaaaa", 1, "Soil Moisture", chartData, nil))

	if !strings.Contains(body, "No data in this range.") {
		t.Errorf("expected empty-range indicator, got %q", body)
	}
	if strings.Contains(body, "alert-error") {
		t.Errorf("expected no alert-error for empty range, got %q", body)
	}
}

func TestSensorHistory_UTCRangeInputsAndFourPresets(t *testing.T) {
	chartData := components.TimeSeriesData{From: 1700000000, To: 1700086400, TimeZone: "UTC"}
	body := renderPage(t, SensorHistory(layoutData(), 3, "leaflab-aaaaaaaaaaaa", 1, "Soil Moisture", chartData, nil))

	for _, want := range []string{
		`data-preset="1h"`,
		`data-preset="24h"`,
		`data-preset="7d"`,
		`data-preset="30d"`,
		`Start (UTC)`,
		`End (UTC)`,
		`type="datetime-local"`,
		`value="2023-11-14T22:13:20"`,
		`value="2023-11-15T22:13:20"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered output, got %q", want, body)
		}
	}
	if got := strings.Count(body, `class="btn btn-sm sensor-history-preset-btn"`); got != 4 {
		t.Errorf("expected 4 preset buttons, got %d", got)
	}
}

func TestSensorHistory_NoAutoRefreshMarkup(t *testing.T) {
	fixtures := map[string]struct {
		chartData components.TimeSeriesData
		loadErr   error
	}{
		"with points": {chartData: components.TimeSeriesData{TimeZone: "UTC", Series: []components.TimeSeries{{Label: "S", Points: []components.TimeSeriesPoint{{T: 1, V: 1}}}}}},
		"empty":       {chartData: components.TimeSeriesData{TimeZone: "UTC"}},
		"load error":  {loadErr: errors.New("leaflab-api unavailable")},
	}
	for name, f := range fixtures {
		t.Run(name, func(t *testing.T) {
			body := renderPage(t, SensorHistory(layoutData(), 3, "leaflab-aaaaaaaaaaaa", 1, "Soil Moisture", f.chartData, f.loadErr))
			if strings.Contains(body, "hx-sse:connect") {
				t.Errorf("[%s] expected no hx-sse:connect", name)
			}
			if strings.Contains(body, "hx-trigger") {
				t.Errorf("[%s] expected no hx-trigger", name)
			}
		})
	}
}

func TestSensorHistory_LoadError_RendersErrorState(t *testing.T) {
	body := renderPage(t, SensorHistory(layoutData(), 3, "leaflab-aaaaaaaaaaaa", 1, "Soil Moisture", components.TimeSeriesData{}, errors.New("leaflab-api unavailable")))

	if !strings.Contains(body, "alert-error") {
		t.Errorf("expected alert-error styling, got %q", body)
	}
	if !strings.Contains(body, "leaflab-api unavailable") {
		t.Errorf("expected error message, got %q", body)
	}
}

func TestSensorHistory_NoContext_FallsBackWithoutError(t *testing.T) {
	body := renderPage(t, SensorHistory(layoutData(), 0, "", 7, "", components.TimeSeriesData{TimeZone: "UTC"}, nil))

	if !strings.Contains(body, "Sensor 7") {
		t.Errorf("expected bare-sensor-id fallback heading, got %q", body)
	}
	if !strings.Contains(body, "/boards") {
		t.Errorf("expected fallback link to /boards, got %q", body)
	}
	if strings.Contains(body, "alert-error") {
		t.Errorf("expected no error styling from missing context, got %q", body)
	}
}
