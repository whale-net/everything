package pages

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

func renderServersComponent(t *testing.T, c templ.Component) string {
	t.Helper()
	var buf bytes.Buffer
	if err := c.Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

// Each host lands in one summary bucket: offline, then draining, else online.
func TestServersSummary_OnlineDrainingOffline(t *testing.T) {
	hosts := []*InfrastructureHost{
		{Server: &manmanpb.Server{Status: "online"}},
		{Server: &manmanpb.Server{Status: "online", DrainState: "draining"}},
		{Server: &manmanpb.Server{Status: "online", DrainState: "drained"}},
		{Server: &manmanpb.Server{Status: "offline", DrainState: "draining"}},
		{Server: &manmanpb.Server{}},
	}
	got := serversSummary(hosts)
	want := ServersSummary{Online: 2, Draining: 1, Offline: 2}
	if got != want {
		t.Errorf("serversSummary = %+v, want %+v", got, want)
	}
}

func TestSchedulingLabel(t *testing.T) {
	cases := map[string]string{"": "Accepting", "schedulable": "Accepting", "draining": "Draining", "drained": "Drained"}
	for state, want := range cases {
		if got := SchedulingLabel(state); got != want {
			t.Errorf("SchedulingLabel(%q) = %q, want %q", state, got, want)
		}
	}
	if !CanDrain("") || !CanDrain("schedulable") || CanDrain("draining") || CanDrain("drained") {
		t.Errorf("CanDrain must hold only for accepting hosts")
	}
}

func TestLastSeenLabel(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cases := map[int64]string{
		0:                      "Never",
		now.Unix() - 8:         "8s ago",
		now.Unix() - 5*60:      "5m ago",
		now.Unix() - 9*24*3600: "9d ago",
	}
	for sec, want := range cases {
		if got := LastSeenLabel(sec, now); got != want {
			t.Errorf("LastSeenLabel(%d) = %q, want %q", sec, got, want)
		}
	}
}

func TestDeploymentsSummary(t *testing.T) {
	h := &InfrastructureHost{Deployments: []HostDeployment{{Status: "running"}, {Status: "crashed"}, {Status: "never_deployed"}}}
	if got := h.DeploymentsSummary(); got != "2 running of 3" && got != "1 running of 3" {
		t.Errorf("DeploymentsSummary = %q", got)
	}
	if h.RunningCount() != 1 || h.CrashedCount() != 1 || h.DeploymentsSummary() != "1 running of 3" {
		t.Errorf("counts = %d running, %d crashed, %q", h.RunningCount(), h.CrashedCount(), h.DeploymentsSummary())
	}
	if got := (&InfrastructureHost{}).DeploymentsSummary(); got != "None" {
		t.Errorf("empty DeploymentsSummary = %q", got)
	}
}

func TestPortsInUseLabel(t *testing.T) {
	ranges := []*manmanpb.PortRange{{Start: 2456, End: 2470, Protocol: "UDP"}, {Start: 8200, End: 8300, Protocol: "UDP"}}
	inUse := []InUsePort{{2456, "UDP"}, {8211, "UDP"}, {2456, "TCP"}, {9000, "UDP"}}
	if got := PortsInUseLabel(ranges, inUse); got != "2 of 116 ports in use" {
		t.Errorf("PortsInUseLabel = %q", got)
	}
	if got := PortsInUseLabel(nil, inUse); !strings.Contains(got, "any host port") {
		t.Errorf("no ranges label = %q", got)
	}
}

func TestHostInUsePorts_AllocationsAndBindingsDeduplicated(t *testing.T) {
	h := &InfrastructureHost{
		AllocatedPorts: []*manmanpb.AllocatedPort{{Port: 2456, Protocol: "udp"}},
		Deployments: []HostDeployment{
			{Ports: []*manmanpb.PortBinding{{HostPort: 2456, Protocol: "UDP"}, {HostPort: 2457, Protocol: "UDP"}}},
		},
	}
	got := HostInUsePorts(h)
	if len(got) != 2 {
		t.Errorf("HostInUsePorts = %v, want 2456/UDP and 2457/UDP", got)
	}
}

func TestServerDrainControls_CopyClaimsNoEffectOnRunning(t *testing.T) {
	html := renderServersComponent(t, ServerDrainControls(&InfrastructureHost{Server: &manmanpb.Server{ServerId: 3, Name: "h3"}}))
	if !strings.Contains(html, "Running ones keep going") || !strings.Contains(html, `hx-confirm="Drain h3?`) {
		t.Errorf("drain copy/confirm missing: %s", html)
	}
	if !strings.Contains(DrainConfirmMessage("h3"), "Running ones keep going") {
		t.Errorf("confirm copy must say running deployments keep going")
	}
}

// The Data-left section never offers an enabled control or a data listing.
func TestServerDataLeftOnHost_DisabledPlaceholder(t *testing.T) {
	html := renderServersComponent(t, serverDataLeftOnHost())
	for _, want := range []string{"Data left on this host", "Not yet supported", "disabled", `aria-disabled="true"`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q: %s", want, html)
		}
	}
	for _, forbidden := range []string{"hx-post", "hx-get", "hx-delete", "href=", "<form", "<table", "Download</", "Delete</"} {
		if strings.Contains(html, forbidden) {
			t.Errorf("must not contain %q: %s", forbidden, html)
		}
	}
}
