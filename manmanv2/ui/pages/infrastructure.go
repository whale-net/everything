package pages

import (
	"fmt"
	"strings"
	"time"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// InfrastructureHost is one host on the Servers page: the Server plus the
// deployments placed on it and the host ports they hold.
type InfrastructureHost struct {
	Server         *manmanpb.Server
	AllocatedPorts []*manmanpb.AllocatedPort
	Deployments    []HostDeployment
}

// HostDeployment is one deployment placed on a host.
type HostDeployment struct {
	ID       int64
	ConfigID int64
	// Label reads "Game / config"; only resolved for the selected host.
	Label string
	// Status is the latest session's status, "never_deployed" without one.
	Status string
	Ports  []*manmanpb.PortBinding
}

// Drain states as Server.drain_state stores them; empty reads as schedulable.
const (
	drainSchedulable = "schedulable"
	drainDraining    = "draining"
	drainDrained     = "drained"
)

// SchedulingLabel is the host's drain state as the Scheduling column shows it.
func SchedulingLabel(state string) string {
	switch state {
	case drainDraining:
		return "Draining"
	case drainDrained:
		return "Drained"
	default:
		return "Accepting"
	}
}

// schedulingBadgeClass colours Accepting green, Draining yellow, Drained grey.
func schedulingBadgeClass(state string) string {
	base := "badge badge-sm badge-soft "
	switch state {
	case drainDraining:
		return base + "badge-warning"
	case drainDrained:
		return base + "badge-neutral"
	default:
		return base + "badge-success"
	}
}

// CanDrain reports whether Drain is the host's action; otherwise Undrain is.
func CanDrain(state string) bool {
	return state == "" || state == drainSchedulable
}

// DrainExplanation is the copy beside Drain or Undrain. Neither touches
// running deployments, and the copy says so.
func DrainExplanation(state string) string {
	if CanDrain(state) {
		return "Stops new deployments here. Running ones keep going until you stop them in Games."
	}
	return "Accepts new deployments here again. Running ones are not affected."
}

// DrainConfirmMessage is Drain's confirmation prompt.
func DrainConfirmMessage(hostName string) string {
	return fmt.Sprintf("Drain %s? New deployments stop being placed here. Running ones keep going until you stop them in Games.", hostName)
}

// DrainToast is the success toast after Drain or Undrain.
func DrainToast(hostName string, drained bool) string {
	if drained {
		return fmt.Sprintf("Draining %s. Running deployments keep going.", hostName)
	}
	return fmt.Sprintf("%s accepts new deployments again.", hostName)
}

// RunningCount is how many of the host's deployments are running.
func (h *InfrastructureHost) RunningCount() int {
	return h.countStatus("running")
}

// CrashedCount is how many of the host's deployments last crashed.
func (h *InfrastructureHost) CrashedCount() int {
	return h.countStatus("crashed")
}

func (h *InfrastructureHost) countStatus(status string) int {
	n := 0
	for _, d := range h.Deployments {
		if d.Status == status {
			n++
		}
	}
	return n
}

// DeploymentsSummary is the Deployments column: "2 running of 2", or "None".
func (h *InfrastructureHost) DeploymentsSummary() string {
	if len(h.Deployments) == 0 {
		return "None"
	}
	return fmt.Sprintf("%d running of %d", h.RunningCount(), len(h.Deployments))
}

// hostPortsLabel lists a deployment's host ports: "2456/udp, 2457/udp".
func hostPortsLabel(bindings []*manmanpb.PortBinding) string {
	parts := make([]string, 0, len(bindings))
	for _, b := range bindings {
		parts = append(parts, fmt.Sprintf("%d/%s", b.GetHostPort(), strings.ToLower(b.GetProtocol())))
	}
	return strings.Join(parts, ", ")
}

// LastSeenLabel is a heartbeat age: seconds under a minute, since hosts
// report every few seconds, then the shared short relative form.
func LastSeenLabel(lastSeen int64, now time.Time) string {
	if lastSeen == 0 {
		return "Never"
	}
	t := components.UnixTime(lastSeen)
	if d := now.Sub(t); d >= 0 && d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d/time.Second))
	}
	return components.RelativeTimeShort(t, now)
}

// InUsePort is a host port a deployment holds, by protocol.
type InUsePort struct {
	Port     int32
	Protocol string
}

// HostInUsePorts is every host port in use on a host: current allocations
// plus the bindings saved on its deployments, de-duplicated.
func HostInUsePorts(host *InfrastructureHost) []InUsePort {
	seen := map[InUsePort]bool{}
	var out []InUsePort
	add := func(port int32, proto string) {
		p := InUsePort{Port: port, Protocol: strings.ToUpper(proto)}
		if port <= 0 || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, a := range host.AllocatedPorts {
		add(a.GetPort(), a.GetProtocol())
	}
	for _, d := range host.Deployments {
		for _, b := range d.Ports {
			add(b.GetHostPort(), b.GetProtocol())
		}
	}
	return out
}

// PortInRanges reports whether p falls in one of ranges with its protocol.
func PortInRanges(p InUsePort, ranges []*manmanpb.PortRange) bool {
	for _, r := range ranges {
		if strings.EqualFold(r.GetProtocol(), p.Protocol) && p.Port >= r.GetStart() && p.Port <= r.GetEnd() {
			return true
		}
	}
	return false
}

// PortsInUseLabel summarises range capacity: "2 of 116 ports in use".
// No ranges leaves host-port assignment unconstrained.
func PortsInUseLabel(ranges []*manmanpb.PortRange, inUse []InUsePort) string {
	if len(ranges) == 0 {
		return "No ranges set, so any host port can be assigned."
	}
	total := 0
	for _, r := range ranges {
		if r.GetEnd() >= r.GetStart() {
			total += int(r.GetEnd()-r.GetStart()) + 1
		}
	}
	used := 0
	for _, p := range inUse {
		if PortInRanges(p, ranges) {
			used++
		}
	}
	return fmt.Sprintf("%d of %d ports in use", used, total)
}
