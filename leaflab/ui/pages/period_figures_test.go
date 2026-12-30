package pages

import (
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestPeriodFigures_WithData(t *testing.T) {
	from := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	minTime := time.Date(2026, 12, 23, 12, 30, 0, 0, time.UTC) // 07:30 in America/New_York (EST)
	maxTime := time.Date(2026, 12, 27, 20, 15, 0, 0, time.UTC) // 15:15 in America/New_York (EST)

	resp := &leaflabapipb.QueryReadingsResponse{
		From:                 timestamppb.New(from),
		To:                   timestamppb.New(to),
		TimeZone:             "America/New_York",
		ExcludedInvalidCount: 3,
		KeptApart:            true,
		Series: []*leaflabapipb.ReadingSeries{
			{
				SensorType: "temperature",
				Unit:       "°C",
				Points: []*leaflabapipb.SeriesPoint{
					{
						Average:        21.5,
						Min:            16.2,
						Max:            27.8,
						SensorCount:    2,
						MinTime:        timestamppb.New(minTime),
						MinSensorId:    11,
						MinSensorLabel: "North Bench",
						MaxTime:        timestamppb.New(maxTime),
						MaxSensorId:    12,
						MaxSensorLabel: "South Bench",
					},
				},
			},
			{
				SensorType: "humidity",
				Unit:       "%",
				Points: []*leaflabapipb.SeriesPoint{
					{
						Average:        55,
						Min:            40,
						Max:            70,
						SensorCount:    1,
						MinTime:        timestamppb.New(minTime),
						MinSensorId:    13,
						MinSensorLabel: "Canopy",
						MaxTime:        timestamppb.New(maxTime),
						MaxSensorId:    13,
						MaxSensorLabel: "Canopy",
					},
				},
			},
		},
	}

	body := renderPage(t, PeriodFigures(resp, nil))

	for _, want := range []string{
		"Last 7 days",
		"2026-12-22 07:00 to 2026-12-29 07:00 (America/New_York)",
		"3 invalid readings were excluded.",
		"not averaged together",
		"temperature (°C)",
		"21.5 °C",
		"2 sensors",
		"27.8 °C",
		"South Bench",
		"2026-12-27 15:15",
		"16.2 °C",
		"North Bench",
		"2026-12-23 07:30",
		"humidity (%)",
		"55 %",
		"1 sensor",
		"70 %",
		"40 %",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered PeriodFigures, got %s", want, body)
		}
	}
	if strings.Contains(body, "inferred from before location history") {
		t.Errorf("did not expect inferred placement note when placement_inferred is false, got %s", body)
	}
}

func TestPeriodFigures_NoData(t *testing.T) {
	from := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	resp := &leaflabapipb.QueryReadingsResponse{
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		TimeZone: "UTC",
		Series: []*leaflabapipb.ReadingSeries{
			{SensorType: "temperature", Unit: "°C"},
		},
	}

	body := renderPage(t, PeriodFigures(resp, nil))

	if !strings.Contains(body, "Last 7 days") {
		t.Errorf("expected heading Last 7 days, got %s", body)
	}
	if !strings.Contains(body, "No data in the last 7 days") {
		t.Errorf("expected empty message, got %s", body)
	}
	if !strings.Contains(body, "2026-12-22 12:00 to 2026-12-29 12:00 (UTC)") {
		t.Errorf("expected period range and timezone, got %s", body)
	}
	if strings.Contains(body, "<table") {
		t.Errorf("expected no figures table when there is no data, got %s", body)
	}
}

func TestPeriodFigures_InferredNote(t *testing.T) {
	resp := &leaflabapipb.QueryReadingsResponse{
		TimeZone:          "UTC",
		PlacementInferred: true,
	}

	body := renderPage(t, PeriodFigures(resp, nil))

	if !strings.Contains(body, "inferred from before location history") {
		t.Errorf("expected inferred placement note, got %s", body)
	}
	if !strings.Contains(body, "No data in the last 7 days") {
		t.Errorf("expected empty message when no points returned, got %s", body)
	}
}

func TestPeriodFigures_LoadError(t *testing.T) {
	body := renderPage(t, PeriodFigures(nil, errors.New("backend timeout")))

	if !strings.Contains(body, "Last 7 days") {
		t.Errorf("expected heading Last 7 days, got %s", body)
	}
	if !strings.Contains(body, "alert-error") {
		t.Errorf("expected inline error alert, got %s", body)
	}
	if !strings.Contains(body, "backend timeout") {
		t.Errorf("expected underlying error message, got %s", body)
	}
}
