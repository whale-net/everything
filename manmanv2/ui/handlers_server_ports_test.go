package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Guards the Servers page network editor (/infrastructure/{id}/network):
// address and port ranges post as one draft, a save over a newer saved
// network is refused, and a range set dropping a port in use blocks Save.

// networkFixture is host-1 from fleetFixture with 2460/udp allocated to a
// session, plus its deployments' bound 2456/udp and 8211/udp.
func networkFixture() *fakeInfrastructureAPIClient {
	api := fleetFixture()
	api.allocatedPorts[1] = []*manmanpb.AllocatedPort{{ServerId: 1, Port: 2460, Protocol: "UDP", SessionId: 9}}
	return api
}

func savedNetworkBase(api *fakeInfrastructureAPIClient) string {
	s := api.servers[0]
	return networkFingerprint(s.GetHostPublicAddress(), s.GetAllowedPortRanges())
}

// networkDraft is host-1's saved network as a posted draft.
func networkDraft(api *fakeInfrastructureAPIClient) url.Values {
	return url.Values{
		"expected_version": {"0"},
		"network_base":     {savedNetworkBase(api)},
		"address":          {"203.0.113.7"},
		"ranges.0.start":   {"2456"}, "ranges.0.end": {"2470"}, "ranges.0.protocol": {"UDP"},
		"ranges.1.start": {"8200"}, "ranges.1.end": {"8300"}, "ranges.1.protocol": {"UDP"},
	}
}

func postNetwork(t *testing.T, api *fakeInfrastructureAPIClient, form url.Values) (int, string, http.Header) {
	t.Helper()
	w := infrastructureHTTP(t, api, http.MethodPost, "/infrastructure/1/network", form, true)
	return w.Code, w.Body.String(), w.Header()
}

func TestServerNetwork_PaneRendersEditorFrame(t *testing.T) {
	_, body := renderServersHTTP(t, networkFixture(), "/servers/1")
	pane := managePane(body)
	for _, want := range []string{
		`data-editor-scope="server:1:network"`,
		`hx-post="/infrastructure/1/network"`,
		`name="expected_version"`,
		`name="network_base"`,
		`name="address"`, `value="203.0.113.7"`,
		">2456-2470/udp<", ">8200-8300/udp<",
		">Edit ranges<",
		`name="ranges.0.start"`, `name="ranges.1.end"`,
		"3 of 116 ports in use",
		"data-editor-unsaved-template",
	} {
		if !strings.Contains(pane, want) {
			t.Errorf("network editor missing %q", want)
		}
	}
	// History is deferred, so it is a disabled unsupported control.
	if !strings.Contains(pane, `disabled aria-disabled="true">History<`) {
		t.Errorf("History must be an unsupported control: %s", pane)
	}
}

func TestServerNetwork_SavesAddressAndRangesTogether(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	form.Set("address", "203.0.113.70")
	form.Set("ranges.1.end", "8299")
	code, body, hdr := postNetwork(t, api, form)
	if code != http.StatusOK {
		t.Fatalf("save status = %d: %s", code, body)
	}
	if len(api.updateRangesCalls) != 1 || len(api.updateRangesCalls[0].GetRanges()) != 2 || api.updateRangesCalls[0].GetRanges()[1].GetEnd() != 8299 {
		t.Fatalf("ranges update = %v", api.updateRangesCalls)
	}
	if len(api.updateServerCalls) != 1 {
		t.Fatalf("address updates = %d, want 1", len(api.updateServerCalls))
	}
	if got := api.updateServerCalls[0]; got.GetHostPublicAddress() != "203.0.113.70" || len(got.GetUpdatePaths()) != 1 || got.GetUpdatePaths()[0] != "host_public_address" {
		t.Errorf("address update = %v", got)
	}
	if !strings.Contains(hdr.Get("HX-Trigger"), `"type":"success"`) {
		t.Errorf("save toast = %q", hdr.Get("HX-Trigger"))
	}
	if !strings.Contains(body, `data-editor-dirty="false"`) || !strings.Contains(body, `value="203.0.113.70"`) {
		t.Errorf("saved editor must render clean with the new values: %s", body)
	}
}

// Clearing the address still sends the field mask, so it clears.
func TestServerNetwork_ClearAddressSendsFieldMask(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	form.Set("address", "")
	if code, body, _ := postNetwork(t, api, form); code != http.StatusOK {
		t.Fatalf("status = %d: %s", code, body)
	}
	if len(api.updateServerCalls) != 1 || api.updateServerCalls[0].GetHostPublicAddress() != "" || len(api.updateServerCalls[0].GetUpdatePaths()) != 1 {
		t.Fatalf("clear address update = %v", api.updateServerCalls)
	}
	if len(api.updateRangesCalls) != 0 {
		t.Errorf("unchanged ranges were rewritten")
	}
}

// A range set that drops a port in use blocks Save inline and keeps the draft.
func TestServerNetwork_DroppingInUsePortBlocksSave(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	form.Set("address", "203.0.113.70")
	form.Set("ranges.0.start", "2461") // drops 2456 (bound) and 2460 (allocated)
	code, body, hdr := postNetwork(t, api, form)
	if code != http.StatusOK {
		t.Fatalf("blocked save must re-render the form with 200, got %d", code)
	}
	if len(api.updateRangesCalls) != 0 || len(api.updateServerCalls) != 0 {
		t.Fatalf("blocked save wrote: ranges=%v server=%v", api.updateRangesCalls, api.updateServerCalls)
	}
	for _, want := range []string{
		"data-port-range-error",
		"drop 2456/udp, 2460/udp",
		"data-editor-validation-errors",
		`value="2461"`, `value="203.0.113.70"`,
		`data-editor-dirty="true"`,
		`x-data="{ editing: true }"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("blocked save missing %q: %s", want, body)
		}
	}
	if !strings.Contains(body, `data-editor-save disabled`) {
		t.Errorf("Save must be disabled while a range drops a port in use: %s", body)
	}
	if !strings.Contains(hdr.Get("HX-Trigger"), `"type":"error"`) {
		t.Errorf("blocked save toast = %q", hdr.Get("HX-Trigger"))
	}
}

// Removing the range that covers a port in use flags it before Save.
func TestServerNetwork_RemoveRangeOpFlagsInUsePort(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	form.Set("op", "range:remove:1") // 8200-8300 covers 8211/udp
	code, body, _ := postNetwork(t, api, form)
	if code != http.StatusOK {
		t.Fatalf("op status = %d", code)
	}
	if len(api.updateRangesCalls) != 0 {
		t.Fatalf("a list op must not save")
	}
	if strings.Contains(body, `name="ranges.1.start"`) || !strings.Contains(body, "drop 8211/udp") || !strings.Contains(body, `data-editor-save disabled`) {
		t.Errorf("remove op must drop the row and block Save: %s", body)
	}
}

func TestServerNetwork_AddRangeOpAppendsEmptyRow(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	form.Set("op", "range:add")
	_, body, _ := postNetwork(t, api, form)
	if !strings.Contains(body, `name="ranges.2.start"`) || strings.Contains(body, "data-port-range-error") {
		t.Errorf("add op must append a row without an error: %s", body)
	}
	if !strings.Contains(body, `data-editor-dirty="true"`) {
		t.Errorf("added row must mark the draft dirty")
	}
}

// No ranges leaves assignment unconstrained, so nothing in use is dropped.
func TestServerNetwork_EmptyRangesSave(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	for _, k := range []string{"ranges.0.start", "ranges.0.end", "ranges.0.protocol", "ranges.1.start", "ranges.1.end", "ranges.1.protocol"} {
		form.Del(k)
	}
	if code, body, _ := postNetwork(t, api, form); code != http.StatusOK || strings.Contains(body, "data-port-range-error") {
		t.Fatalf("empty ranges save = %d %s", code, body)
	}
	if len(api.updateRangesCalls) != 1 || len(api.updateRangesCalls[0].GetRanges()) != 0 {
		t.Errorf("empty ranges not saved: %v", api.updateRangesCalls)
	}
}

func TestServerNetwork_InvalidRangeKeepsDraft(t *testing.T) {
	cases := map[string][2]string{
		"not a number": {"abc", "2470"},
		"reversed":     {"2470", "2456"},
		"out of range": {"0", "2470"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			api := networkFixture()
			form := networkDraft(api)
			form.Set("ranges.0.start", c[0])
			form.Set("ranges.0.end", c[1])
			code, body, _ := postNetwork(t, api, form)
			if code != http.StatusOK || len(api.updateRangesCalls) != 0 {
				t.Fatalf("invalid range: status %d, writes %v", code, api.updateRangesCalls)
			}
			if !strings.Contains(body, "Fix the highlighted ranges.") || !strings.Contains(body, "input-error") || !strings.Contains(body, `value="`+c[0]+`"`) {
				t.Errorf("invalid range must stay inline with the draft: %s", body)
			}
		})
	}
}

func TestServerNetwork_DuplicateRangeRejected(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	form.Set("ranges.1.start", "2456")
	form.Set("ranges.1.end", "2470")
	_, body, _ := postNetwork(t, api, form)
	if len(api.updateRangesCalls) != 0 || !strings.Contains(body, "listed twice") {
		t.Errorf("duplicate range must be rejected: %s", body)
	}
}

// A draft loaded before someone else's save is refused, never overwrites.
func TestServerNetwork_StaleDraftRefused(t *testing.T) {
	api := networkFixture()
	form := networkDraft(api)
	form.Set("address", "203.0.113.70")
	api.servers[0].HostPublicAddress = "198.51.100.1" // saved elsewhere meanwhile
	code, body, _ := postNetwork(t, api, form)
	if code != http.StatusOK || len(api.updateServerCalls) != 0 || len(api.updateRangesCalls) != 0 {
		t.Fatalf("stale draft: status %d, writes %v %v", code, api.updateServerCalls, api.updateRangesCalls)
	}
	if !strings.Contains(body, "data-editor-save-failed") || !strings.Contains(body, "Someone else changed") || !strings.Contains(body, `value="203.0.113.70"`) {
		t.Errorf("stale draft must keep the draft with the reason: %s", body)
	}
}

// A failed save keeps the draft with Retry.
func TestServerNetwork_FailedSaveKeepsDraft(t *testing.T) {
	api := networkFixture()
	api.updateRangesErr = status.Error(codes.Unavailable, "down")
	form := networkDraft(api)
	form.Set("ranges.1.end", "8299")
	code, body, _ := postNetwork(t, api, form)
	if code != http.StatusOK {
		t.Fatalf("failed save status = %d", code)
	}
	if !strings.Contains(body, "data-editor-retry") || !strings.Contains(body, `value="8299"`) {
		t.Errorf("failed save must keep the draft with Retry: %s", body)
	}
}

func TestServerNetwork_GetIsDiscard(t *testing.T) {
	api := networkFixture()
	w := infrastructureHTTP(t, api, http.MethodGet, "/infrastructure/1/network", nil, true)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(body), "<form") || !strings.Contains(body, `value="203.0.113.7"`) || !strings.Contains(body, `data-editor-dirty="false"`) {
		t.Errorf("discard = %d %s", w.Code, body)
	}
}

func TestServerNetwork_ChangesCount(t *testing.T) {
	st := &serverNetworkState{address: "a", ranges: []*manmanpb.PortRange{{Start: 1, End: 2, Protocol: "UDP"}}}
	d := serverNetworkDraft{address: "b", ranges: rangeDrafts([]*manmanpb.PortRange{{Start: 1, End: 3, Protocol: "UDP"}})}
	if got := st.changes(d); got != 3 {
		t.Errorf("changes = %d, want 3 (address, one removed, one added)", got)
	}
	if got := st.changes(serverNetworkDraft{address: "a", ranges: rangeDrafts(st.ranges)}); got != 0 {
		t.Errorf("unchanged draft changes = %d", got)
	}
}

func TestParsePortRangeInput(t *testing.T) {
	if r, msg := parsePortRangeInput(" 2456 ", "2470", "udp"); msg != "" || r.GetStart() != 2456 || r.GetEnd() != 2470 || r.GetProtocol() != "UDP" {
		t.Errorf("valid range = %v %q", r, msg)
	}
	for _, c := range [][3]string{{"x", "1", "TCP"}, {"10", "5", "TCP"}, {"1", "70000", "TCP"}, {"1", "2", "SCTP"}} {
		if r, msg := parsePortRangeInput(c[0], c[1], c[2]); r != nil || msg == "" {
			t.Errorf("parsePortRangeInput(%v) accepted", c)
		}
	}
}

// An address failure after the ranges were written restores the old ranges,
// keeps the draft, and a Retry of the same draft is not refused as stale.
func TestServerNetwork_AddressFailureRollsBackRanges(t *testing.T) {
	api := networkFixture()
	saved := api.servers[0].GetAllowedPortRanges()
	api.updateServerErr = status.Error(codes.Unavailable, "down")
	form := networkDraft(api)
	form.Set("address", "203.0.113.70")
	form.Set("ranges.1.end", "8299")

	code, body, _ := postNetwork(t, api, form)
	if code != http.StatusOK {
		t.Fatalf("failed save status = %d", code)
	}
	if len(api.updateRangesCalls) != 2 {
		t.Fatalf("range writes = %d, want the save and the restore", len(api.updateRangesCalls))
	}
	restore := api.updateRangesCalls[1].GetRanges()
	if len(restore) != len(saved) || restore[1].GetEnd() != 8300 {
		t.Errorf("restore sent %v, want the original ranges", restore)
	}
	if !strings.Contains(body, "data-editor-retry") || !strings.Contains(body, `value="8299"`) || !strings.Contains(body, `value="203.0.113.70"`) {
		t.Errorf("failed save must keep the draft with Retry: %s", body)
	}

	api.updateServerErr = nil
	code, body, _ = postNetwork(t, api, form)
	if code != http.StatusOK || strings.Contains(body, "Someone else changed") || strings.Contains(body, "data-editor-save-failed") {
		t.Fatalf("Retry refused: %d %s", code, body)
	}
	if got := api.servers[0]; got.GetHostPublicAddress() != "203.0.113.70" || got.GetAllowedPortRanges()[1].GetEnd() != 8299 {
		t.Errorf("Retry did not save the draft: %v", got)
	}
}

// When the restore also fails, the editor says the ranges were saved but
// the address was not.
func TestServerNetwork_FailedRollbackReportsPartialSave(t *testing.T) {
	api := networkFixture()
	api.updateServerErr = status.Error(codes.Unavailable, "down")
	api.updateRangesErrs = []error{nil, status.Error(codes.Unavailable, "down")}
	form := networkDraft(api)
	form.Set("address", "203.0.113.70")
	form.Set("ranges.1.end", "8299")

	code, body, hdr := postNetwork(t, api, form)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if !strings.Contains(body, "The port ranges were saved but the public address was not") || !strings.Contains(hdr.Get("HX-Trigger"), "public address was not") {
		t.Errorf("partial save not reported: %s / %s", body, hdr.Get("HX-Trigger"))
	}
	if strings.Contains(body, "data-editor-save-failed") || strings.Contains(body, "Nothing was written") {
		t.Errorf("partial save must not claim nothing was written: %s", body)
	}
	if !strings.Contains(body, "data-editor-validation-warnings") || !strings.Contains(body, `data-editor-dirty="true"`) || !strings.Contains(body, `value="203.0.113.70"`) {
		t.Errorf("partial save must keep the address draft unsaved with a warning: %s", body)
	}

	// Re-post the rendered draft: Save again finishes the address.
	base := ""
	if i := strings.Index(body, `name="network_base" value="`); i >= 0 {
		rest := body[i+len(`name="network_base" value="`):]
		base = rest[:strings.Index(rest, `"`)]
	}
	if base == "" || base == form.Get("network_base") {
		t.Fatalf("partial save must rebase the draft on the saved ranges, base = %q", base)
	}
	form.Set("network_base", base)
	api.updateServerErr = nil
	code, body, _ = postNetwork(t, api, form)
	if code != http.StatusOK || strings.Contains(body, "Someone else changed") || strings.Contains(body, "data-editor-save-failed") {
		t.Fatalf("Save again refused: %d %s", code, body)
	}
	if api.servers[0].GetHostPublicAddress() != "203.0.113.70" {
		t.Errorf("Save again did not save the address: %v", api.servers[0])
	}
}
