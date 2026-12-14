package components

import (
	"context"
	"strings"
	"testing"
)

func TestStatusLabel_EveryEnum(t *testing.T) {
	cases := map[string]string{
		// session
		"pending": "Pending", "starting": "Starting", "running": "Running",
		"stopping": "Stopping", "stopped": "Stopped", "crashed": "Crashed",
		"completed": "Completed", "lost": "Lost",
		// server / game config
		"online": "Online", "offline": "Offline", "active": "Active", "inactive": "Inactive",
		// backup / workshop / actions / verify
		"failed": "Failed", "success": "Succeeded", "validation_error": "Validation error",
		"downloading": "Downloading", "installed": "Installed", "removed": "Removed",
		"started": "Started", "expired": "Expired", "in_progress": "In progress",
		"dispatched": "Dispatched", "no_host_available": "No host available",
		// deployment rollup
		"never_deployed": "Never deployed", "never started": "Never started",
		// normalisation
		"RUNNING": "Running", " Never-Deployed ": "Never deployed", "": "Unknown",
	}
	for in, want := range cases {
		if got := StatusLabel(in); got != want {
			t.Errorf("StatusLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDeploymentStatus_Label(t *testing.T) {
	for s, want := range map[DeploymentStatus]string{
		DeploymentRunning: "Running", DeploymentStopped: "Stopped", DeploymentNeverDeployed: "Never deployed",
	} {
		if got := s.Label(); got != want {
			t.Errorf("%q.Label() = %q, want %q", s, got, want)
		}
	}
}

func TestStatusBadge_RendersLabelNotEnum(t *testing.T) {
	var b strings.Builder
	if err := StatusBadge("never_deployed").Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), ">Never deployed<") || strings.Contains(b.String(), "never_deployed") {
		t.Errorf("badge = %q", b.String())
	}
}

func TestStatusBadgeClass_Tones(t *testing.T) {
	cases := map[string]string{
		"running": "badge-success", "crashed": "badge-error", "starting": "badge-warning",
		"deployed": "badge-primary", "stopped": "badge-neutral", "never_deployed": "badge-neutral",
	}
	for in, want := range cases {
		if got := StatusBadgeClass(in); !strings.HasSuffix(got, want) {
			t.Errorf("StatusBadgeClass(%q) = %q, want suffix %q", in, got, want)
		}
	}
}

func TestStatusDotClass(t *testing.T) {
	cases := []struct {
		status, want string
		dimmed       bool
	}{
		{"running", "bg-success", false},
		{"crashed", "bg-error", false},
		{"starting", "bg-warning", false},
		{"stopped", "bg-base-content", true},
		{"never_deployed", "bg-base-content", true},
		{"offline", "bg-base-content", true},
		// Unmapped statuses stay visible on dark themes, where bg-neutral vanishes.
		{"rebalancing", "bg-base-content/70", false},
	}
	for _, c := range cases {
		got := StatusDotClass(c.status)
		if !strings.Contains(got, c.want) {
			t.Errorf("StatusDotClass(%q) = %q, want %q", c.status, got, c.want)
		}
		if strings.Contains(got, "bg-neutral") {
			t.Errorf("StatusDotClass(%q) = %q, bg-neutral is invisible on night/oled", c.status, got)
		}
		if strings.Contains(got, "opacity-40") != c.dimmed {
			t.Errorf("StatusDotClass(%q) = %q, dimmed want %v", c.status, got, c.dimmed)
		}
	}
}
