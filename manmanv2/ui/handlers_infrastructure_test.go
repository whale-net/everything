package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// This file guards the SPA Servers page (handleServers), its live rows
// (/infrastructure/hosts) and the host routes the manage pane posts to
// (handleInfrastructureAction): drain/undrain and the network editor.
//
// fakeInfrastructureAPIClient covers that call graph. Any other
// ManManAPIClient call panics on the nil embedded interface, deliberately.
type fakeInfrastructureAPIClient struct {
	manmanpb.ManManAPIClient

	servers        []*manmanpb.Server
	allocatedPorts map[int64][]*manmanpb.AllocatedPort
	listPortsErr   error
	deployments    map[int64][]*manmanpb.ServerGameConfig
	sessions       []*manmanpb.Session
	configs        map[int64]*manmanpb.GameConfig
	games          map[int64]*manmanpb.Game

	drainCalls    []int64
	undrainCalls  []int64
	drainResult   *manmanpb.Server
	undrainResult *manmanpb.Server
	drainErr      error

	getServerOverride map[int64]*manmanpb.Server

	updateServerCalls []*manmanpb.UpdateServerRequest
	updateRangesCalls []*manmanpb.UpdateServerAllowedPortRangesRequest
	updateRangesErr   error
	// updateRangesErrs fail successive range writes in order; nil entries succeed.
	updateRangesErrs []error
	updateServerErr  error
}

func newFakeInfrastructureAPIClient() *fakeInfrastructureAPIClient {
	return &fakeInfrastructureAPIClient{
		allocatedPorts:    map[int64][]*manmanpb.AllocatedPort{},
		deployments:       map[int64][]*manmanpb.ServerGameConfig{},
		configs:           map[int64]*manmanpb.GameConfig{},
		games:             map[int64]*manmanpb.Game{},
		getServerOverride: map[int64]*manmanpb.Server{},
	}
}

func (f *fakeInfrastructureAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	return &manmanpb.ListServersResponse{Servers: f.servers}, nil
}

func (f *fakeInfrastructureAPIClient) ListAllocatedPorts(ctx context.Context, in *manmanpb.ListAllocatedPortsRequest, opts ...grpc.CallOption) (*manmanpb.ListAllocatedPortsResponse, error) {
	if f.listPortsErr != nil {
		return nil, f.listPortsErr
	}
	return &manmanpb.ListAllocatedPortsResponse{Ports: f.allocatedPorts[in.GetServerId()]}, nil
}

func (f *fakeInfrastructureAPIClient) ListServerGameConfigs(ctx context.Context, in *manmanpb.ListServerGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListServerGameConfigsResponse, error) {
	return &manmanpb.ListServerGameConfigsResponse{Configs: f.deployments[in.GetServerId()]}, nil
}

func (f *fakeInfrastructureAPIClient) ListSessions(ctx context.Context, in *manmanpb.ListSessionsRequest, opts ...grpc.CallOption) (*manmanpb.ListSessionsResponse, error) {
	return &manmanpb.ListSessionsResponse{Sessions: f.sessions}, nil
}

func (f *fakeInfrastructureAPIClient) GetGameConfig(ctx context.Context, in *manmanpb.GetGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigResponse, error) {
	if c, ok := f.configs[in.GetConfigId()]; ok {
		return &manmanpb.GetGameConfigResponse{Config: c}, nil
	}
	return nil, status.Error(codes.NotFound, "no config")
}

func (f *fakeInfrastructureAPIClient) GetGame(ctx context.Context, in *manmanpb.GetGameRequest, opts ...grpc.CallOption) (*manmanpb.GetGameResponse, error) {
	if g, ok := f.games[in.GetGameId()]; ok {
		return &manmanpb.GetGameResponse{Game: g}, nil
	}
	return nil, status.Error(codes.NotFound, "no game")
}

func (f *fakeInfrastructureAPIClient) DrainServer(ctx context.Context, in *manmanpb.DrainServerRequest, opts ...grpc.CallOption) (*manmanpb.DrainServerResponse, error) {
	f.drainCalls = append(f.drainCalls, in.GetServerId())
	if f.drainErr != nil {
		return nil, f.drainErr
	}
	result := f.drainResult
	if result == nil {
		result = &manmanpb.Server{ServerId: in.GetServerId(), Name: "host-x", DrainState: "draining"}
	}
	return &manmanpb.DrainServerResponse{Server: result}, nil
}

func (f *fakeInfrastructureAPIClient) UndrainServer(ctx context.Context, in *manmanpb.UndrainServerRequest, opts ...grpc.CallOption) (*manmanpb.UndrainServerResponse, error) {
	f.undrainCalls = append(f.undrainCalls, in.GetServerId())
	result := f.undrainResult
	if result == nil {
		result = &manmanpb.Server{ServerId: in.GetServerId(), Name: "host-x", DrainState: "schedulable"}
	}
	return &manmanpb.UndrainServerResponse{Server: result}, nil
}

func (f *fakeInfrastructureAPIClient) GetServer(ctx context.Context, in *manmanpb.GetServerRequest, opts ...grpc.CallOption) (*manmanpb.GetServerResponse, error) {
	if s, ok := f.getServerOverride[in.GetServerId()]; ok {
		return &manmanpb.GetServerResponse{Server: s}, nil
	}
	for _, s := range f.servers {
		if s.GetServerId() == in.GetServerId() {
			return &manmanpb.GetServerResponse{Server: s}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "server not found")
}

func (f *fakeInfrastructureAPIClient) UpdateServer(ctx context.Context, in *manmanpb.UpdateServerRequest, opts ...grpc.CallOption) (*manmanpb.UpdateServerResponse, error) {
	f.updateServerCalls = append(f.updateServerCalls, in)
	if f.updateServerErr != nil {
		return nil, f.updateServerErr
	}
	for _, s := range f.servers {
		if s.GetServerId() == in.GetServerId() {
			s.HostPublicAddress = in.GetHostPublicAddress()
		}
	}
	return &manmanpb.UpdateServerResponse{}, nil
}

func (f *fakeInfrastructureAPIClient) UpdateServerAllowedPortRanges(ctx context.Context, in *manmanpb.UpdateServerAllowedPortRangesRequest, opts ...grpc.CallOption) (*manmanpb.UpdateServerAllowedPortRangesResponse, error) {
	if f.updateRangesErr != nil {
		return nil, f.updateRangesErr
	}
	f.updateRangesCalls = append(f.updateRangesCalls, in)
	if n := len(f.updateRangesCalls) - 1; n < len(f.updateRangesErrs) && f.updateRangesErrs[n] != nil {
		return nil, f.updateRangesErrs[n]
	}
	for _, s := range f.servers {
		if s.GetServerId() == in.GetServerId() {
			s.AllowedPortRanges = in.GetRanges()
		}
	}
	return &manmanpb.UpdateServerAllowedPortRangesResponse{Ranges: in.GetRanges()}, nil
}

func renderServersHTTP(t *testing.T, api *fakeInfrastructureAPIClient, target string) (int, string) {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api}}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	app.handleServers(w, req)
	return w.Code, w.Body.String()
}

func infrastructureHTTP(t *testing.T, api *fakeInfrastructureAPIClient, method, target string, form url.Values, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api}}
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	app.handleInfrastructureAction(w, req)
	return w
}

// hostRow isolates one host's <tr> in the Servers list.
func hostRow(t *testing.T, body string, serverID int64) string {
	t.Helper()
	marker := fmt.Sprintf(`id="host-row-%d"`, serverID)
	idx := strings.Index(body, marker)
	if idx < 0 {
		t.Fatalf("host row %q not found in body", marker)
	}
	start := strings.LastIndex(body[:idx], "<tr")
	end := strings.Index(body[idx:], "</tr>")
	if start < 0 || end < 0 {
		t.Fatalf("malformed host row %q", marker)
	}
	return body[start : idx+end+len("</tr>")]
}

// managePane isolates the selected host's manage pane; "" when absent.
func managePane(body string) string {
	idx := strings.Index(body, `id="server-manage-pane"`)
	if idx < 0 {
		return ""
	}
	start := strings.LastIndex(body[:idx], "<aside")
	end := strings.Index(body[idx:], "</aside>")
	if start < 0 || end < 0 {
		return ""
	}
	return body[start : idx+end+len("</aside>")]
}

// paneSection isolates a pane section from its id up to the next marker.
func paneSection(t *testing.T, pane, id, next string) string {
	t.Helper()
	idx := strings.Index(pane, `id="`+id+`"`)
	if idx < 0 {
		t.Fatalf("section %q missing from pane: %s", id, pane)
	}
	start := strings.LastIndex(pane[:idx], "<div")
	end := len(pane) - idx
	if next != "" {
		if e := strings.Index(pane[idx:], `id="`+next+`"`); e >= 0 {
			end = e
		}
	}
	return pane[start : idx+end]
}

// fleetFixture is three hosts: host-1 (default, accepting) runs two of
// three deployments with one crashed, host-2 is draining with none, and
// host-3 is offline and drained.
func fleetFixture() *fakeInfrastructureAPIClient {
	api := newFakeInfrastructureAPIClient()
	now := time.Now().Unix()
	api.servers = []*manmanpb.Server{
		{ServerId: 1, Name: "host-1", Status: "online", IsDefault: true, HostPublicAddress: "203.0.113.7", LastSeen: now - 8,
			AllowedPortRanges: []*manmanpb.PortRange{{Start: 2456, End: 2470, Protocol: "UDP"}, {Start: 8200, End: 8300, Protocol: "UDP"}}},
		{ServerId: 2, Name: "host-2", Status: "online", DrainState: "draining", LastSeen: now - 5},
		{ServerId: 3, Name: "host-3", Status: "offline", DrainState: "drained", HostPublicAddress: "203.0.113.11", LastSeen: now - 9*24*3600},
	}
	api.deployments[1] = []*manmanpb.ServerGameConfig{
		{ServerGameConfigId: 101, ServerId: 1, GameConfigId: 11, PortBindings: []*manmanpb.PortBinding{{ContainerPort: 2456, HostPort: 2456, Protocol: "UDP"}}},
		{ServerGameConfigId: 102, ServerId: 1, GameConfigId: 21, PortBindings: []*manmanpb.PortBinding{{ContainerPort: 8211, HostPort: 8211, Protocol: "UDP"}}},
		{ServerGameConfigId: 103, ServerId: 1, GameConfigId: 11},
	}
	api.sessions = []*manmanpb.Session{
		{SessionId: 1, ServerGameConfigId: 101, Status: "running", StartedAt: now - 60},
		{SessionId: 2, ServerGameConfigId: 102, Status: "stopped", StartedAt: now - 600},
		{SessionId: 3, ServerGameConfigId: 102, Status: "running", StartedAt: now - 30},
		{SessionId: 4, ServerGameConfigId: 103, Status: "crashed", StartedAt: now - 90},
	}
	api.configs[11] = &manmanpb.GameConfig{ConfigId: 11, GameId: 1, Name: "vanilla"}
	api.configs[21] = &manmanpb.GameConfig{ConfigId: 21, GameId: 2, Name: "pvp"}
	api.games[1] = &manmanpb.Game{GameId: 1, Name: "Valheim"}
	api.games[2] = &manmanpb.Game{GameId: 2, Name: "Palworld"}
	return api
}

func TestServers_HostsTableColumns(t *testing.T) {
	code, body := renderServersHTTP(t, fleetFixture(), "/servers")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}
	for _, h := range []string{"<th>Server</th>", "<th>Status</th>", "<th>Scheduling</th>", "<th>Address</th>", "<th>Deployments</th>", "<th>Last seen</th>"} {
		if !strings.Contains(body, h) {
			t.Errorf("table missing header %s", h)
		}
	}
	cases := []struct {
		id    int64
		wants []string
	}{
		{1, []string{"host-1", ">Default<", ">Online<", ">Accepting<", "203.0.113.7", "2 running of 3", ">1 crashed<", "8s ago", `href="/servers/1"`}},
		{2, []string{"host-2", ">Online<", ">Draining<", "Not set", ">None<", "5s ago"}},
		{3, []string{"host-3", ">Offline<", ">Drained<", "203.0.113.11", ">None<", "9d ago"}},
	}
	for _, tc := range cases {
		row := hostRow(t, body, tc.id)
		for _, want := range tc.wants {
			if !strings.Contains(row, want) {
				t.Errorf("host %d row missing %q: %s", tc.id, want, row)
			}
		}
	}
	if strings.Contains(hostRow(t, body, 2), ">Default<") {
		t.Errorf("non-default host shows the Default badge")
	}
	if managePane(body) != "" {
		t.Errorf("no host selected, but a manage pane rendered")
	}
}

func TestServers_FleetSummaryOnlineDrainingOffline(t *testing.T) {
	api := fleetFixture()
	api.servers = append(api.servers, &manmanpb.Server{ServerId: 4, Name: "host-4", Status: "online"})
	_, body := renderServersHTTP(t, api, "/servers")
	for _, want := range []string{">2 online<", ">1 draining<", ">1 offline<"} {
		if !strings.Contains(body, want) {
			t.Errorf("fleet summary missing %q", want)
		}
	}
}

func TestServers_EmptyFleetRendersEmptyState(t *testing.T) {
	code, body := renderServersHTTP(t, newFakeInfrastructureAPIClient(), "/servers")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}
	if !strings.Contains(body, "No hosts found") {
		t.Errorf("empty fleet missing empty state: %s", body)
	}
}

// A per-host allocated-ports failure degrades that row, never the page.
func TestServers_AllocatedPortsFailureDegradesRow(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{{ServerId: 1, Name: "erroring-host"}}
	api.listPortsErr = errors.New("boom")

	code, body := renderServersHTTP(t, api, "/servers")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}
	row := hostRow(t, body, 1)
	if !strings.Contains(row, "erroring-host") || !strings.Contains(row, ">Accepting<") {
		t.Errorf("row missing name/scheduling floor: %s", row)
	}
}

// Rows refresh without a reload: the tbody polls /infrastructure/hosts,
// which answers with the rows and the header counts only.
func TestServers_RowsRefreshWithoutReload(t *testing.T) {
	api := fleetFixture()
	_, body := renderServersHTTP(t, api, "/servers/2")
	for _, want := range []string{`id="servers-rows"`, `hx-get="/infrastructure/hosts?sel=2"`, `hx-trigger="every 10s"`, `hx-swap="outerHTML"`} {
		if !strings.Contains(body, want) {
			t.Errorf("rows tbody missing %q", want)
		}
	}

	api.servers[1].DrainState = "drained"
	w := infrastructureHTTP(t, api, http.MethodGet, "/infrastructure/hosts?sel=2", nil, true)
	if w.Code != http.StatusOK {
		t.Fatalf("live rows status = %d: %s", w.Code, w.Body.String())
	}
	live := w.Body.String()
	if strings.Contains(live, "<html") || strings.Contains(live, "server-manage-pane") {
		t.Errorf("live rows must be a fragment: %s", live)
	}
	if !strings.HasPrefix(strings.TrimSpace(live), "<tbody") {
		t.Errorf("live rows must start with the tbody: %s", live)
	}
	if !strings.Contains(hostRow(t, live, 2), ">Drained<") || !strings.Contains(hostRow(t, live, 2), "bg-primary/10") {
		t.Errorf("live row 2 not refreshed or not highlighted: %s", hostRow(t, live, 2))
	}
	if !strings.Contains(live, `id="servers-summary"`) || !strings.Contains(live, `hx-swap-oob="true"`) || !strings.Contains(live, ">2 online<") {
		t.Errorf("live response missing out-of-band summary counts: %s", live)
	}
}

func TestServers_SelectionByPathAndQuery(t *testing.T) {
	api := fleetFixture()
	for _, target := range []string{"/servers/2", "/servers?sel=2"} {
		code, body := renderServersHTTP(t, api, target)
		if code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", target, code)
		}
		pane := managePane(body)
		if !strings.Contains(pane, `id="host-manage-2"`) || !strings.Contains(pane, "host-2") {
			t.Errorf("%s: pane is not host 2's: %s", target, pane)
		}
		if !strings.Contains(hostRow(t, body, 2), "bg-primary/10") || strings.Contains(hostRow(t, body, 1), "bg-primary/10") {
			t.Errorf("%s: wrong row highlighted", target)
		}
		if !strings.Contains(pane, `href="/servers"`) || !strings.Contains(pane, `aria-label="Close"`) {
			t.Errorf("%s: pane missing close link", target)
		}
	}
	code, body := renderServersHTTP(t, api, "/servers/99")
	if code != http.StatusOK || managePane(body) != "" {
		t.Errorf("/servers/99: status = %d, pane = %q; want 200 and no pane", code, managePane(body))
	}
}

func TestServers_ManagePaneDrainForAcceptingHost(t *testing.T) {
	_, body := renderServersHTTP(t, fleetFixture(), "/servers/1")
	drain := paneSection(t, managePane(body), "server-drain-controls", "server-deployments")
	for _, want := range []string{
		`hx-post="/infrastructure/1/drain"`,
		`hx-confirm="Drain host-1?`,
		`hx-target="#server-drain-controls"`,
		`hx-indicator="#server-drain-pending"`,
		`id="server-drain-pending"`,
		"btn-soft btn-error",
		">Drain<",
		"Running ones keep going",
	} {
		if !strings.Contains(drain, want) {
			t.Errorf("drain controls missing %q: %s", want, drain)
		}
	}
	if strings.Contains(drain, ">Undrain<") {
		t.Errorf("accepting host must not offer Undrain: %s", drain)
	}
	// The copy must not claim draining touches running deployments.
	lower := strings.ToLower(drain)
	for _, forbidden := range []string{"stops every session", "stops sessions", "evict"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("drain copy claims an effect on running deployments (%q): %s", forbidden, drain)
		}
	}
}

func TestServers_ManagePaneUndrainForDrainingAndDrainedHosts(t *testing.T) {
	for _, id := range []int64{2, 3} {
		_, body := renderServersHTTP(t, fleetFixture(), fmt.Sprintf("/servers/%d", id))
		drain := paneSection(t, managePane(body), "server-drain-controls", "server-deployments")
		for _, want := range []string{fmt.Sprintf(`hx-post="/infrastructure/%d/undrain"`, id), ">Undrain<", "btn-soft btn-success", `hx-indicator="#server-drain-pending"`, "Running ones are not affected"} {
			if !strings.Contains(drain, want) {
				t.Errorf("host %d drain controls missing %q: %s", id, want, drain)
			}
		}
		if strings.Contains(drain, "hx-confirm") || strings.Contains(drain, ">Drain<") {
			t.Errorf("host %d: Undrain must not confirm and Drain must not show: %s", id, drain)
		}
	}
}

func TestServers_ManagePaneListsDeployments(t *testing.T) {
	_, body := renderServersHTTP(t, fleetFixture(), "/servers/1")
	deps := paneSection(t, managePane(body), "server-deployments", "server-data-left")
	for _, want := range []string{
		"Deployments here",
		`href="/deployments/101"`, ">Valheim / vanilla<", "2456/udp",
		`href="/deployments/102"`, ">Palworld / pvp<", "8211/udp",
		`href="/deployments/103"`, ">Crashed<", ">Running<",
	} {
		if !strings.Contains(deps, want) {
			t.Errorf("deployments list missing %q: %s", want, deps)
		}
	}

	_, body = renderServersHTTP(t, fleetFixture(), "/servers/2")
	if !strings.Contains(managePane(body), "No deployments on this host.") {
		t.Errorf("host without deployments missing empty copy")
	}
}

// The "Data left on this host" section is a disabled placeholder.
func TestServers_DataLeftOnHostIsDisabledPlaceholder(t *testing.T) {
	_, body := renderServersHTTP(t, fleetFixture(), "/servers/1")
	section := paneSection(t, managePane(body), "server-data-left", "server-network")
	for _, want := range []string{"Data left on this host", `data-unsupported="true"`, "Not yet supported", "disabled"} {
		if !strings.Contains(section, want) {
			t.Errorf("Data-left section missing %q: %s", want, section)
		}
	}
	for _, forbidden := range []string{"hx-post", "hx-get", "href=", "<form", `type="submit"`} {
		if strings.Contains(section, forbidden) {
			t.Errorf("Data-left section must not contain %q: %s", forbidden, section)
		}
	}
}

// Hosts register themselves: nothing on the page adds or deletes one.
func TestServers_NoAddOrDeleteServer(t *testing.T) {
	for _, target := range []string{"/servers", "/servers/1"} {
		_, body := renderServersHTTP(t, fleetFixture(), target)
		lower := strings.ToLower(body)
		for _, forbidden := range []string{"add server", "new server", "delete server", "remove server", "/delete", "hx-delete", "servers/new"} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("%s contains %q", target, forbidden)
			}
		}
	}
}

func TestServers_NoSGCTerminology(t *testing.T) {
	_, body := renderServersHTTP(t, fleetFixture(), "/servers/1")
	lower := strings.ToLower(body)
	for _, forbidden := range []string{"sgc", "server game config"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("Servers page contains %q", forbidden)
		}
	}
}

func TestServerDrain_HTMXSwapsControlsWithToast(t *testing.T) {
	api := fleetFixture()
	api.drainResult = &manmanpb.Server{ServerId: 1, Name: "host-1", DrainState: "draining"}
	w := infrastructureHTTP(t, api, http.MethodPost, "/infrastructure/1/drain", nil, true)
	if w.Code != http.StatusOK {
		t.Fatalf("drain status = %d: %s", w.Code, w.Body.String())
	}
	if len(api.drainCalls) != 1 || api.drainCalls[0] != 1 || len(api.undrainCalls) != 0 {
		t.Fatalf("drainCalls = %v undrainCalls = %v, want [1] / []", api.drainCalls, api.undrainCalls)
	}
	body := w.Body.String()
	for _, want := range []string{`id="server-drain-controls"`, ">Undrain<", `id="host-scheduling-1"`, `hx-swap-oob="true"`, ">Draining<"} {
		if !strings.Contains(body, want) {
			t.Errorf("drain response missing %q: %s", want, body)
		}
	}
	trigger := w.Header().Get("HX-Trigger")
	if !strings.Contains(trigger, `"type":"success"`) || !strings.Contains(trigger, "Draining host-1") {
		t.Errorf("drain toast = %q", trigger)
	}

	api.undrainResult = &manmanpb.Server{ServerId: 1, Name: "host-1", DrainState: "schedulable"}
	w = infrastructureHTTP(t, api, http.MethodPost, "/infrastructure/1/undrain", nil, true)
	body = w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, ">Drain<") || !strings.Contains(body, ">Accepting<") {
		t.Errorf("undrain response = %d %s", w.Code, body)
	}
	if !strings.Contains(w.Header().Get("HX-Trigger"), "host-1 accepts new deployments again") {
		t.Errorf("undrain toast = %q", w.Header().Get("HX-Trigger"))
	}
}

func TestServerDrain_FailureToastsWithoutSwap(t *testing.T) {
	api := fleetFixture()
	api.drainErr = status.Error(codes.FailedPrecondition, "host is offline")
	w := infrastructureHTTP(t, api, http.MethodPost, "/infrastructure/1/drain", nil, true)
	if w.Code < 400 {
		t.Fatalf("drain failure status = %d, want an error", w.Code)
	}
	if w.Header().Get("HX-Reswap") != "none" || !strings.Contains(w.Header().Get("HX-Trigger"), `"type":"error"`) {
		t.Errorf("failure must toast without swapping: reswap=%q trigger=%q", w.Header().Get("HX-Reswap"), w.Header().Get("HX-Trigger"))
	}
}

func TestServerDrain_PlainPostReturnsToHost(t *testing.T) {
	api := fleetFixture()
	w := infrastructureHTTP(t, api, http.MethodPost, "/infrastructure/42/drain", nil, false)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/servers/42" {
		t.Fatalf("drain: status = %d Location = %q, want 303 /servers/42", w.Code, w.Header().Get("Location"))
	}
	w = infrastructureHTTP(t, api, http.MethodGet, "/infrastructure/42/drain", nil, false)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET drain status = %d, want 405", w.Code)
	}
}

func TestInfrastructure_RetiredRoutesRedirectToHost(t *testing.T) {
	for _, path := range []string{"/infrastructure/6/update-address", "/infrastructure/6/ports/set", "/infrastructure/6/ports/remove", "/infrastructure/6/ports/edit"} {
		w := infrastructureHTTP(t, newFakeInfrastructureAPIClient(), http.MethodPost, path, nil, false)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/servers/6" {
			t.Errorf("%s: status = %d Location = %q, want 303 /servers/6", path, w.Code, w.Header().Get("Location"))
		}
	}
	w := infrastructureHTTP(t, newFakeInfrastructureAPIClient(), http.MethodPost, "/infrastructure/6/nope", nil, false)
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown sub-route status = %d, want 404", w.Code)
	}
}

func TestServers_LegacySubpathsRedirectToHost(t *testing.T) {
	app := &App{grpc: &ControlClient{api: newFakeInfrastructureAPIClient()}}
	cases := map[string]string{
		"/servers/5/update-address": "/servers/5",
		"/servers/5/ports/edit":     "/servers/5",
		"/servers/abc/ports/set":    "/servers",
	}
	for path, wantLoc := range cases {
		w := httptest.NewRecorder()
		app.handleServers(w, httptest.NewRequest(http.MethodPost, path, nil))
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != wantLoc {
			t.Errorf("%s: status = %d Location = %q, want 301 %q", path, w.Code, w.Header().Get("Location"), wantLoc)
		}
	}
	w := httptest.NewRecorder()
	app.handleServers(w, httptest.NewRequest(http.MethodPost, "/servers/5", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /servers/5 status = %d, want 405", w.Code)
	}
}

func TestHandleInfrastructure_RedirectsToServers(t *testing.T) {
	app := &App{grpc: &ControlClient{api: newFakeInfrastructureAPIClient()}}
	cases := map[string]string{
		"/infrastructure":          "/servers",
		"/infrastructure?manage=7": "/servers/7",
	}
	for target, wantLoc := range cases {
		w := httptest.NewRecorder()
		app.handleInfrastructure(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != wantLoc {
			t.Errorf("%s: status = %d Location = %q, want 301 %q", target, w.Code, w.Header().Get("Location"), wantLoc)
		}
	}
}
