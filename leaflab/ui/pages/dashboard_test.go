package pages

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/ui/components"
)

func renderDashboardForTest(t *testing.T, model DashboardPageModel) string {
	t.Helper()
	var buf bytes.Buffer
	if err := DashboardPage(model).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render DashboardPage: %v", err)
	}
	return buf.String()
}

func TestDashboardPageRendersChartsControlsAndSilentSensors(t *testing.T) {
	model := DashboardPageModel{
		Layout:       components.LayoutData{Title: "Greenhouse Dashboard"},
		Title:        "Greenhouse Dashboard",
		BasePath:     "/regions/10/dashboard",
		From:         1700000000,
		To:           1700086400,
		TimeZone:     "America/New_York",
		ActivePreset: "24h",
		Charts: []DashboardChart{
			{
				ID:         "chart-temp",
				Title:      "temperature (C)",
				SensorType: "temperature",
				Unit:       "C",
				Data: components.TimeSeriesData{
					From:     1700000000,
					To:       1700086400,
					TimeZone: "America/New_York",
					Series: []components.TimeSeries{
						{Label: "S1 · B1 · Greenhouse", Unit: "C", Points: []components.TimeSeriesPoint{{T: 1700010000, V: 21, Min: 21, Max: 21, Count: 1}}},
						{Label: "temperature average", Unit: "C", IsAverage: true, Points: []components.TimeSeriesPoint{{T: 1700010000, V: 21, Min: 21, Max: 21, Count: 1}}},
					},
				},
			},
		},
		SilentSensors: []SilentSensor{
			{SensorID: 9, SensorName: "Bench B Humidity", BoardName: "ESP-9", SensorType: "humidity", CurrentLocationPath: "Greenhouse / Bench B"},
		},
	}

	out := renderDashboardForTest(t, model)
	for _, want := range []string{
		"Greenhouse Dashboard",
		"data-preset=\"24h\"",
		"data-preset=\"7d\"",
		"data-preset=\"30d\"",
		"America/New_York",
		"dashboard-timezone-badge",
		"rangeselect",
		"dashboard-chart-card",
		"temperature (C)",
		"Bench B Humidity",
		"Greenhouse / Bench B",
		"No data",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dashboard HTML missing %q", want)
		}
	}
	if strings.Contains(out, "dashboard-empty-state") {
		t.Errorf("empty state should not render when charts have points")
	}
}

func TestDashboardPageEmptyStateOmitsEmptyCharts(t *testing.T) {
	model := DashboardPageModel{
		Layout:   components.LayoutData{Title: "Empty"},
		Title:    "Empty Dashboard",
		BasePath: "/boards/1/dashboard",
		From:     1700000000,
		To:       1700086400,
		TimeZone: "UTC",
		Charts:   nil,
		SilentSensors: []SilentSensor{
			{SensorID: 1, SensorName: "Quiet Sensor"},
		},
	}

	out := renderDashboardForTest(t, model)
	if !strings.Contains(out, "No data in this range") {
		t.Errorf("expected empty-state message")
	}
	if strings.Contains(out, "dashboard-chart-card") {
		t.Errorf("must not render empty chart cards when there is no data")
	}
	if !strings.Contains(out, "Quiet Sensor") {
		t.Errorf("expected silent sensor listed even in empty state")
	}
}

func TestDashboardPageLoadError(t *testing.T) {
	out := renderDashboardForTest(t, DashboardPageModel{
		Layout:  components.LayoutData{Title: "Err"},
		Title:   "Err Dashboard",
		LoadErr: errors.New("boom"),
	})
	if !strings.Contains(out, "alert-error") || !strings.Contains(out, "boom") {
		t.Errorf("expected error alert with message")
	}
}

func TestDashboardPageEmptySeriesChartRendersEmptyState(t *testing.T) {
	out := renderDashboardForTest(t, DashboardPageModel{
		Layout:   components.LayoutData{Title: "EmptyPts"},
		Title:    "Empty Points Dashboard",
		BasePath: "/types/temp/dashboard",
		From:     1700000000,
		To:       1700086400,
		TimeZone: "UTC",
		Charts: []DashboardChart{
			{
				ID:         "chart-empty",
				Title:      "temperature (C)",
				SensorType: "temperature",
				Unit:       "C",
				Data: components.TimeSeriesData{
					Series: []components.TimeSeries{{Label: "S1", Unit: "C", Points: nil}},
				},
			},
		},
	})
	if !strings.Contains(out, "No data in this range") {
		t.Errorf("expected empty state when chart series has no points")
	}
	if strings.Contains(out, "dashboard-chart-card") {
		t.Errorf("must not render empty chart card when series has no points")
	}
}

func TestDashboardPagePreservesExtraQueryParams(t *testing.T) {
	out := renderDashboardForTest(t, DashboardPageModel{
		Layout:   components.LayoutData{Title: "Type"},
		Title:    "Type Dashboard",
		BasePath: "/dashboards/sensor-type",
		From:     1700000000,
		To:       1700086400,
		TimeZone: "UTC",
		BaseQuery: map[string][]string{
			"type":   {"temperature"},
			"preset": {"7d"},
		},
	})
	if !strings.Contains(out, `name="type" value="temperature"`) {
		t.Errorf("expected hidden input preserving type query param")
	}
	if strings.Contains(out, `name="preset"`) {
		t.Errorf("must not emit hidden preset input in range form")
	}
	if !strings.Contains(out, `data-extra-query="type=temperature"`) {
		t.Errorf("expected data-extra-query to include type=temperature and drop preset")
	}
}
