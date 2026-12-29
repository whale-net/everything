package pages

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/ui/components"
)

func renderDashboardTypePickerForTest(t *testing.T, model DashboardTypePickerModel) string {
	t.Helper()
	var buf bytes.Buffer
	if err := DashboardTypePicker(model).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render DashboardTypePicker: %v", err)
	}
	return buf.String()
}

func TestDashboardTypePickerListsTypesWithLinks(t *testing.T) {
	out := renderDashboardTypePickerForTest(t, DashboardTypePickerModel{
		Layout:      components.LayoutData{Title: "Sensor Type Dashboards"},
		SensorTypes: []string{"humidity", "soil moisture", "temperature"},
	})
	for _, want := range []string{
		"Sensor Type Dashboards",
		`href="/dashboards/types/humidity"`,
		"humidity",
		`href="/dashboards/types/soil%20moisture"`,
		"soil moisture",
		`href="/dashboards/types/temperature"`,
		"temperature",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("picker HTML missing %q", want)
		}
	}
	if strings.Contains(out, "No sensor types found") {
		t.Errorf("must not show empty state when sensor types are present")
	}
}

func TestDashboardTypePickerEmptyState(t *testing.T) {
	out := renderDashboardTypePickerForTest(t, DashboardTypePickerModel{
		Layout:      components.LayoutData{Title: "Sensor Type Dashboards"},
		SensorTypes: nil,
	})
	if !strings.Contains(out, "No sensor types found") {
		t.Errorf("expected empty state message when no sensor types exist")
	}
}

func TestDashboardTypePickerLoadError(t *testing.T) {
	out := renderDashboardTypePickerForTest(t, DashboardTypePickerModel{
		Layout:  components.LayoutData{Title: "Sensor Type Dashboards"},
		LoadErr: errors.New("api unavailable"),
	})
	if !strings.Contains(out, "alert-error") || !strings.Contains(out, "api unavailable") {
		t.Errorf("expected error alert with message")
	}
}
