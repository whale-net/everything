package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
)

// This file guards the SPA Servers page (handleServers) and the host
// mutation routes it posts to (handleInfrastructureAction): host list
// badges, the manage pane's drain/undrain and network forms, and the
// disabled "Data left on this host" placeholder.
//
// fakeInfrastructureAPIClient covers that call graph: ListServers,
// ListAllocatedPorts, DrainServer, UndrainServer, GetServer. Any other
// ManManAPIClient call panics on the nil embedded interface, deliberately.
type fakeInfrastructureAPIClient struct {
	manmanpb.ManManAPIClient

	servers        []*manmanpb.Server
	allocatedPorts map[int64][]*manmanpb.AllocatedPort
	listPortsErr   error

	drainCalls   []int64
	undrainCalls []int64
	drainResult  *manmanpb.Server
	undrainResult *manmanpb.Server

	getServerOverride map[int64]*manmanpb.Server
}

func newFakeInfrastructureAPIClient() *fakeInfrastructureAPIClient {
	return &fakeInfrastructureAPIClient{
		allocatedPorts:    map[int64][]*manmanpb.AllocatedPort{},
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

func (f *fakeInfrastructureAPIClient) DrainServer(ctx context.Context, in *manmanpb.DrainServerRequest, opts ...grpc.CallOption) (*manmanpb.DrainServerResponse, error) {
	f.drainCalls = append(f.drainCalls, in.GetServerId())
	result := f.drainResult
	if result == nil {
		result = &manmanpb.Server{ServerId: in.GetServerId(), DrainState: "draining"}
	}
	return &manmanpb.DrainServerResponse{Server: result}, nil
}

func (f *fakeInfrastructureAPIClient) UndrainServer(ctx context.Context, in *manmanpb.UndrainServerRequest, opts ...grpc.CallOption) (*manmanpb.UndrainServerResponse, error) {
	f.undrainCalls = append(f.undrainCalls, in.GetServerId())
	result := f.undrainResult
	if result == nil {
		result = &manmanpb.Server{ServerId: in.GetServerId(), DrainState: "schedulable"}
	}
	return &manmanpb.UndrainServerResponse{Server: result}, nil
}

func (f *fakeInfrastructureAPIClient) GetServer(ctx context.Context, in *manmanpb.GetServerRequest, opts ...grpc.CallOption) (*manmanpb.GetServerResponse, error) {
	if f.getServerOverride != nil {
		if s, ok := f.getServerOverride[in.GetServerId()]; ok {
			return &manmanpb.GetServerResponse{Server: s}, nil
		}
	}
	for _, s := range f.servers {
		if s.GetServerId() == in.GetServerId() {
			return &manmanpb.GetServerResponse{Server: s}, nil
		}
	}
	return nil, http.ErrAbortHandler
}

// TestHandleInfrastructureUpdateAddress_SendsFieldMask guards #1528's
// clear-via-field-mask contract (per #1527), now served from
// "/infrastructure/{id}/update-address" (moved here from the retired
// handleServerUpdateAddress by task #2372): both a non-empty and an empty
// submitted value must send update_paths == ["host_public_address"] on the
// outgoing UpdateServerRequest, so an empty submission clears the field via
// the mask rather than falling back to update-all semantics.
func TestHandleInfrastructureUpdateAddress_SendsFieldMask(t *testing.T) {
	cases := []struct {
		name        string
		submitted   string
		wantAddress string
	}{
		{name: "non-empty value", submitted: "game.example.com:27015", wantAddress: "game.example.com:27015"},
		{name: "empty value clears", submitted: "", wantAddress: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotReq *manmanpb.UpdateServerRequest
			api := &stubInfrastructureUpdateServerClient{
				updateServerFunc: func(ctx context.Context, in *manmanpb.UpdateServerRequest, opts ...grpc.CallOption) (*manmanpb.UpdateServerResponse, error) {
					gotReq = in
					return &manmanpb.UpdateServerResponse{}, nil
				},
			}
			app := &App{grpc: &ControlClient{api: api}}

			form := "host_public_address=" + tc.submitted
			req := httptest.NewRequest(http.MethodPost, "/infrastructure/6/update-address", strings.NewReader(form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()

			app.handleInfrastructureUpdateAddress(w, req, "6")

			if w.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want %d; body = %s", w.Code, http.StatusSeeOther, w.Body.String())
			}
			if got, want := w.Header().Get("Location"), "/servers/6"; got != want {
				t.Errorf("Location = %q, want %q", got, want)
			}

			if gotReq == nil {
				t.Fatalf("expected UpdateServer to be called")
			}
			if gotReq.ServerId != 6 {
				t.Errorf("ServerId = %d, want 6", gotReq.ServerId)
			}
			if gotReq.HostPublicAddress != tc.wantAddress {
				t.Errorf("HostPublicAddress = %q, want %q", gotReq.HostPublicAddress, tc.wantAddress)
			}
			wantPaths := []string{"host_public_address"}
			if len(gotReq.UpdatePaths) != len(wantPaths) || gotReq.UpdatePaths[0] != wantPaths[0] {
				t.Errorf("UpdatePaths = %v, want %v", gotReq.UpdatePaths, wantPaths)
			}
		})
	}
}

// TestHandleInfrastructureUpdateAddress_RejectsNonPost guards NFR2/FR10-
// adjacent hygiene: this handler must only accept POST, not silently accept
// a GET that could be triggered by a prefetch or a stray link.
func TestHandleInfrastructureUpdateAddress_RejectsNonPost(t *testing.T) {
	called := false
	api := &stubInfrastructureUpdateServerClient{
		updateServerFunc: func(ctx context.Context, in *manmanpb.UpdateServerRequest, opts ...grpc.CallOption) (*manmanpb.UpdateServerResponse, error) {
			called = true
			return &manmanpb.UpdateServerResponse{}, nil
		},
	}
	app := &App{grpc: &ControlClient{api: api}}

	req := httptest.NewRequest(http.MethodGet, "/infrastructure/6/update-address", nil)
	w := httptest.NewRecorder()

	app.handleInfrastructureUpdateAddress(w, req, "6")

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
	if called {
		t.Errorf("expected UpdateServer not to be called for a GET request")
	}
}

// stubInfrastructureUpdateServerClient embeds the (nil)
// manmanpb.ManManAPIClient interface so it satisfies the full interface
// without implementing every RPC -- only updateServerFunc is exercised by
// the tests above; any other method call would nil-panic, the desired
// failure mode for an unexpected call.
type stubInfrastructureUpdateServerClient struct {
	manmanpb.ManManAPIClient
	updateServerFunc func(ctx context.Context, in *manmanpb.UpdateServerRequest, opts ...grpc.CallOption) (*manmanpb.UpdateServerResponse, error)
}

func (s *stubInfrastructureUpdateServerClient) UpdateServer(ctx context.Context, in *manmanpb.UpdateServerRequest, opts ...grpc.CallOption) (*manmanpb.UpdateServerResponse, error) {
	return s.updateServerFunc(ctx, in, opts...)
}

func renderServersHTTP(t *testing.T, api *fakeInfrastructureAPIClient, target string) (int, string) {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api}}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	app.handleServers(w, req)
	return w.Code, w.Body.String()
}

func postInfrastructureActionHTTP(t *testing.T, api *fakeInfrastructureAPIClient, target string) *httptest.ResponseRecorder {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api}}
	req := httptest.NewRequest(http.MethodPost, target, nil)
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

// dataLeftSection isolates the "Data left on this host" section of a pane.
func dataLeftSection(t *testing.T, pane string) string {
	t.Helper()
	idx := strings.Index(pane, `id="server-data-left"`)
	if idx < 0 {
		t.Fatalf("Data left on this host section missing from pane: %s", pane)
	}
	start := strings.LastIndex(pane[:idx], "<div")
	end := strings.Index(pane[idx:], `id="server-network"`)
	if end < 0 {
		end = len(pane) - idx
	}
	return pane[start : idx+end]
}

func TestServers_ListsHostsWithStatusAndSchedulingBadges(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{
		{ServerId: 1, Name: "host-alpha", Status: "online", DrainState: ""},
		{ServerId: 2, Name: "host-beta", Status: "online", DrainState: "draining"},
		{ServerId: 3, Name: "host-gamma", Status: "offline", DrainState: "drained"},
		{ServerId: 4, Name: "host-delta"},
	}

	code, body := renderServersHTTP(t, api, "/servers")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}

	cases := []struct {
		id                  int64
		name, status, drain string
	}{
		{1, "host-alpha", ">online<", ">schedulable<"},
		{2, "host-beta", ">online<", ">draining<"},
		{3, "host-gamma", ">offline<", ">drained<"},
		{4, "host-delta", ">unknown<", ">schedulable<"},
	}
	for _, tc := range cases {
		row := hostRow(t, body, tc.id)
		for _, want := range []string{tc.name, tc.status, tc.drain, fmt.Sprintf(`href="/servers/%d"`, tc.id)} {
			if !strings.Contains(row, want) {
				t.Errorf("host %d row missing %q: %s", tc.id, want, row)
			}
		}
	}
	if managePane(body) != "" {
		t.Errorf("no host selected, but a manage pane rendered")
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
	if !strings.Contains(row, "erroring-host") || !strings.Contains(row, ">schedulable<") {
		t.Errorf("row missing name/drain badge floor: %s", row)
	}
}

func TestServers_SelectionByPathAndQuery(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{
		{ServerId: 1, Name: "host-alpha"},
		{ServerId: 2, Name: "host-beta"},
	}

	for _, target := range []string{"/servers/2", "/servers?sel=2"} {
		code, body := renderServersHTTP(t, api, target)
		if code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", target, code)
		}
		pane := managePane(body)
		if !strings.Contains(pane, `id="host-manage-2"`) || !strings.Contains(pane, "host-beta") {
			t.Errorf("%s: pane is not host 2's: %s", target, pane)
		}
		if strings.Contains(pane, `id="host-manage-1"`) {
			t.Errorf("%s: pane also renders host 1", target)
		}
		if !strings.Contains(hostRow(t, body, 2), "bg-primary/10") {
			t.Errorf("%s: selected row not highlighted", target)
		}
		if strings.Contains(hostRow(t, body, 1), "bg-primary/10") {
			t.Errorf("%s: unselected row highlighted", target)
		}
		if !strings.Contains(body, `href="/servers/2"`) || !strings.Contains(body, ">Refresh<") {
			t.Errorf("%s: missing Refresh control keeping the selection", target)
		}
	}

	// An unknown host id renders the list with no pane.
	code, body := renderServersHTTP(t, api, "/servers/99")
	if code != http.StatusOK || managePane(body) != "" {
		t.Errorf("/servers/99: status = %d, pane = %q; want 200 and no pane", code, managePane(body))
	}
}

func TestServers_ManagePaneDrainUndrainPostToExistingRoutes(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{
		{ServerId: 1, Name: "schedulable-host", DrainState: ""},
		{ServerId: 2, Name: "drained-host", DrainState: "drained"},
		{ServerId: 3, Name: "draining-host", DrainState: "draining"},
	}

	_, body := renderServersHTTP(t, api, "/servers/1")
	pane := managePane(body)
	if !strings.Contains(pane, `action="/infrastructure/1/drain"`) || !strings.Contains(pane, ">Drain<") {
		t.Errorf("schedulable host pane missing Drain form: %s", pane)
	}
	if strings.Contains(pane, "/undrain") || strings.Contains(pane, ">Undrain<") {
		t.Errorf("schedulable host pane must not offer Undrain: %s", pane)
	}
	lower := strings.ToLower(pane)
	if !strings.Contains(lower, "stops every session") {
		t.Errorf("drain confirm copy does not say running sessions stop: %s", pane)
	}

	_, body = renderServersHTTP(t, api, "/servers/2")
	pane = managePane(body)
	if !strings.Contains(pane, `action="/infrastructure/2/undrain"`) || !strings.Contains(pane, ">Undrain<") {
		t.Errorf("drained host pane missing Undrain form: %s", pane)
	}
	if strings.Contains(pane, `action="/infrastructure/2/drain"`) {
		t.Errorf("drained host pane must not offer Drain: %s", pane)
	}
	if !strings.Contains(strings.ToLower(pane), "does not restart") {
		t.Errorf("undrain confirm copy does not say nothing restarts: %s", pane)
	}

	_, body = renderServersHTTP(t, api, "/servers/3")
	pane = managePane(body)
	if !strings.Contains(pane, ">draining<") || strings.Contains(pane, ">drained<") {
		t.Errorf("draining host pane must badge draining, not drained: %s", pane)
	}
}

func TestServers_ManagePaneNetworkFormsPostToExistingRoutes(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{{
		ServerId:          1,
		Name:              "host-alpha",
		HostPublicAddress: "alpha.example.com:27015",
		AllowedPortRanges: []*manmanpb.PortRange{
			{Start: 25565, End: 25570, Protocol: "TCP"},
			{Start: 27015, End: 27020, Protocol: "UDP"},
		},
	}}

	code, body := renderServersHTTP(t, api, "/servers/1")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}
	pane := managePane(body)
	for _, want := range []string{
		`action="/infrastructure/1/update-address"`,
		`name="host_public_address"`,
		`value="alpha.example.com:27015"`,
		"25565-25570",
		"27015-27020",
		"/infrastructure/1/ports/set",
		"/infrastructure/1/ports/remove",
		"/infrastructure/1/ports/edit?start=25565&amp;end=25570&amp;protocol=TCP",
	} {
		if !strings.Contains(pane, want) {
			t.Errorf("manage pane missing %q", want)
		}
	}
	if strings.Contains(pane, "/servers/1/") {
		t.Errorf("manage pane posts to a /servers/{id}/... route instead of /infrastructure: %s", pane)
	}
}

// ListServers may omit port ranges; the pane falls back to GetServer.
func TestServers_ManagePaneFallsBackToGetServerForPortRanges(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{{ServerId: 1, Name: "host-alpha"}}
	api.getServerOverride[1] = &manmanpb.Server{
		ServerId:          1,
		Name:              "host-alpha",
		AllowedPortRanges: []*manmanpb.PortRange{{Start: 25565, End: 25570, Protocol: "TCP"}},
	}

	_, body := renderServersHTTP(t, api, "/servers/1")
	if !strings.Contains(managePane(body), "25565-25570") {
		t.Errorf("pane missing GetServer fallback range: %s", managePane(body))
	}
}

// The "Data left on this host" section is a disabled placeholder: no
// listing, no Download/Delete action, nothing that posts or navigates.
func TestServers_DataLeftOnHostIsDisabledPlaceholder(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{{ServerId: 1, Name: "host-alpha"}}

	_, body := renderServersHTTP(t, api, "/servers/1")
	section := dataLeftSection(t, managePane(body))

	for _, want := range []string{"Data left on this host", `data-unsupported="true"`, "Not yet supported", "disabled"} {
		if !strings.Contains(section, want) {
			t.Errorf("Data-left section missing %q: %s", want, section)
		}
	}
	for _, forbidden := range []string{"hx-post", "hx-get", "hx-delete", "href=", "<form", "<table", `type="submit"`} {
		if strings.Contains(section, forbidden) {
			t.Errorf("Data-left section must not contain %q: %s", forbidden, section)
		}
	}
	if n := strings.Count(section, "<button"); n != 1 || !strings.Contains(section, `<button type="button" class="btn btn-sm btn-ghost" disabled`) {
		t.Errorf("Data-left section must have exactly one disabled button, got %d: %s", n, section)
	}
}

func TestServers_NoSGCTerminology(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	api.servers = []*manmanpb.Server{{ServerId: 1, Name: "host-alpha", DrainState: "draining"}}

	_, body := renderServersHTTP(t, api, "/servers/1")
	lower := strings.ToLower(body)
	for _, forbidden := range []string{"sgc", "server game config"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("Servers page contains %q", forbidden)
		}
	}
}

func TestServers_LegacySubpathsRedirectToHost(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	app := &App{grpc: &ControlClient{api: api}}
	cases := map[string]string{
		"/servers/5/update-address": "/servers/5",
		"/servers/5/ports/edit":     "/servers/5",
		"/servers/abc/ports/set":    "/servers",
	}
	for path, wantLoc := range cases {
		w := httptest.NewRecorder()
		app.handleServers(w, httptest.NewRequest(http.MethodPost, path, nil))
		if w.Code != http.StatusMovedPermanently {
			t.Errorf("%s status = %d, want 301", path, w.Code)
		}
		if loc := w.Header().Get("Location"); loc != wantLoc {
			t.Errorf("%s Location = %q, want %q", path, loc, wantLoc)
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
		if w.Code != http.StatusMovedPermanently {
			t.Errorf("%s status = %d, want 301", target, w.Code)
		}
		if loc := w.Header().Get("Location"); loc != wantLoc {
			t.Errorf("%s Location = %q, want %q", target, loc, wantLoc)
		}
	}
}

func TestHandleInfrastructureAction_DrainUndrainTargetHostAndReturnToServers(t *testing.T) {
	api := newFakeInfrastructureAPIClient()
	w := postInfrastructureActionHTTP(t, api, "/infrastructure/42/drain")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/servers/42" {
		t.Fatalf("drain: status = %d Location = %q, want 303 /servers/42", w.Code, w.Header().Get("Location"))
	}
	if len(api.drainCalls) != 1 || api.drainCalls[0] != 42 || len(api.undrainCalls) != 0 {
		t.Fatalf("drain: drainCalls = %v undrainCalls = %v, want [42] / []", api.drainCalls, api.undrainCalls)
	}

	api = newFakeInfrastructureAPIClient()
	w = postInfrastructureActionHTTP(t, api, "/infrastructure/7/undrain")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/servers/7" {
		t.Fatalf("undrain: status = %d Location = %q, want 303 /servers/7", w.Code, w.Header().Get("Location"))
	}
	if len(api.undrainCalls) != 1 || api.undrainCalls[0] != 7 || len(api.drainCalls) != 0 {
		t.Fatalf("undrain: undrainCalls = %v drainCalls = %v, want [7] / []", api.undrainCalls, api.drainCalls)
	}
}
