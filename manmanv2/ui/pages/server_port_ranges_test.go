package pages

import (
	"strings"
	"testing"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

func networkFormFixture() ServerNetworkForm {
	return ServerNetworkForm{
		ServerID: 2,
		Frame:    components.EditorFrameData{Scope: "server:2:network", SaveURL: ServerNetworkURL(2), DiscardURL: ServerNetworkURL(2)},
		Address:  "203.0.113.8",
		Ranges: []PortRangeDraft{
			{Start: "25565", End: "25570", Protocol: "TCP"},
			{Start: "27015", End: "27020", Protocol: "UDP"},
		},
		PortsLabel: "0 of 12 ports in use",
	}
}

func TestServerNetworkEditor_ChipsRowsAndOps(t *testing.T) {
	body := renderPage(t, ServerNetworkEditor(networkFormFixture()))
	for _, want := range []string{
		`hx-post="/infrastructure/2/network"`,
		`name="address"`, `value="203.0.113.8"`,
		">25565-25570/tcp<", ">27015-27020/udp<",
		`name="ranges.0.start"`, `name="ranges.1.protocol"`,
		`value="range:add"`, `value="range:remove:1"`,
		"0 of 12 ports in use",
		`x-data="{ editing: false }"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("network editor missing %q", want)
		}
	}
}

func TestServerNetworkEditor_RangesErrorReplacesCapacityLine(t *testing.T) {
	f := networkFormFixture()
	f.RangesError = "These ranges drop 27016/udp."
	f.EditRanges = true
	f.Frame.State = components.EditorInvalid
	f.Frame.Errors = []components.FieldError{{Field: "ranges", Message: f.RangesError}}
	body := renderPage(t, ServerNetworkEditor(f))
	if !strings.Contains(body, "text-error") || !strings.Contains(body, "drop 27016/udp") || strings.Contains(body, "ports in use") {
		t.Errorf("ranges error must replace the capacity line: %s", body)
	}
	if !strings.Contains(body, "data-editor-save disabled") {
		t.Errorf("Save must be disabled: %s", body)
	}
}
