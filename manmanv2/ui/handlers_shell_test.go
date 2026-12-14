package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"google.golang.org/grpc"
)

// shellTestNow is noon on a fixed day; "today" starts at shellTestToday.
var (
	shellTestNow   = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	shellTestToday = time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC).Unix()
)

// fakeShellAPIClient backs the jump search and shell status list reads.
type fakeShellAPIClient struct {
	manmanpb.ManManAPIClient
}

func (f *fakeShellAPIClient) ListGames(ctx context.Context, in *manmanpb.ListGamesRequest, opts ...grpc.CallOption) (*manmanpb.ListGamesResponse, error) {
	return &manmanpb.ListGamesResponse{Games: []*manmanpb.Game{
		{GameId: 1, Name: "Ark"},
		{GameId: 2, Name: "Valheim"},
	}}, nil
}

func (f *fakeShellAPIClient) ListGameConfigs(ctx context.Context, in *manmanpb.ListGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigsResponse, error) {
	return &manmanpb.ListGameConfigsResponse{Configs: []*manmanpb.GameConfig{
		{ConfigId: 10, GameId: 1, Name: "Vanilla"},
		{ConfigId: 20, GameId: 2, Name: "Hardcore"},
	}}, nil
}

func (f *fakeShellAPIClient) ListServerGameConfigs(ctx context.Context, in *manmanpb.ListServerGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListServerGameConfigsResponse, error) {
	return &manmanpb.ListServerGameConfigsResponse{Configs: []*manmanpb.ServerGameConfig{
		{ServerGameConfigId: 100, ServerId: 7, GameConfigId: 10},
		{ServerGameConfigId: 200, ServerId: 7, GameConfigId: 20},
		{ServerGameConfigId: 201, ServerId: 8, GameConfigId: 20},
	}}, nil
}

func (f *fakeShellAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	return &manmanpb.ListServersResponse{Servers: []*manmanpb.Server{
		{ServerId: 7, Name: "alpha-box", Status: "online", HostPublicAddress: "203.0.113.7"},
		{ServerId: 8, Name: "zeta-box", Status: "offline", HostPublicAddress: "198.51.100.8"},
	}}, nil
}

func (f *fakeShellAPIClient) ListSessions(ctx context.Context, in *manmanpb.ListSessionsRequest, opts ...grpc.CallOption) (*manmanpb.ListSessionsResponse, error) {
	if len(in.GetStatusFilter()) > 0 {
		return &manmanpb.ListSessionsResponse{Sessions: []*manmanpb.Session{
			{SessionId: 3, ServerGameConfigId: 201, Status: "crashed", StartedAt: shellTestToday - 7200, EndedAt: shellTestToday + 60},
			{SessionId: 2, ServerGameConfigId: 201, Status: "crashed", StartedAt: shellTestToday - 7200, EndedAt: shellTestToday - 60},
		}}, nil
	}
	return &manmanpb.ListSessionsResponse{Sessions: []*manmanpb.Session{
		{SessionId: 1, ServerGameConfigId: 100, Status: "running", StartedAt: 100},
		{SessionId: 3, ServerGameConfigId: 201, Status: "crashed", StartedAt: 100},
	}}, nil
}

func (f *fakeShellAPIClient) ListBackups(ctx context.Context, in *manmanpb.ListBackupsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupsResponse, error) {
	return &manmanpb.ListBackupsResponse{Backups: []*manmanpb.Backup{
		{BackupId: 1, Status: "failed", CreatedAt: shellTestToday + 3600},
		{BackupId: 2, Status: "failed", CreatedAt: shellTestToday - 3600},
	}}, nil
}

// newShellFixture returns the app plus a mux whose AUTH_MODE=none user holds
// the "*" role (an Admin). Calling the handlers directly, without the mux,
// leaves no user in context: a non-Admin.
func newShellFixture(t *testing.T) (*App, *http.ServeMux) {
	t.Helper()
	orig := shellNow
	shellNow = func() time.Time { return shellTestNow }
	t.Cleanup(func() { shellNow = orig })
	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "shell-test-secret-at-least-32-bytes-long!!",
		SessionName:   "manmanv2_ui_shell_test_session",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	app := &App{auth: auth, grpc: &ControlClient{api: &fakeShellAPIClient{}}}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return app, mux
}

func htmxGet(target string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	return req
}

var jumpLinkRe = regexp.MustCompile(`<a href="([^"]+)" class="[^"]*" data-jump-kind="([^"]+)">`)

func jumpLinks(body string) map[string]string {
	out := map[string]string{}
	for _, m := range jumpLinkRe.FindAllStringSubmatch(body, -1) {
		out[m[1]] = m[2]
	}
	return out
}

func TestShellSearch_AdminFindsServerByAddress(t *testing.T) {
	_, mux := newShellFixture(t)
	w := serve(mux, htmxGet("/shell/search?q=198.51.100"))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /shell/search = %d: %s", w.Code, w.Body.String())
	}
	links := jumpLinks(w.Body.String())
	if links[components.ServersURL(8)] != string(components.JumpServer) {
		t.Errorf("Admin address search must find zeta-box; got %v", links)
	}
	if len(links) != 1 {
		t.Errorf("address must match only the server; got %v", links)
	}
}

func TestShellSearch_NonAdminNeverGetsServers(t *testing.T) {
	app, _ := newShellFixture(t)
	w := httptest.NewRecorder()
	app.handleShellSearch(w, htmxGet("/shell/search?q=alpha"))
	links := jumpLinks(w.Body.String())
	for url, kind := range links {
		if kind == string(components.JumpServer) {
			t.Errorf("non-Admin got server result %s", url)
		}
	}
	// Deployments on alpha-box stay findable by server name.
	for _, id := range []int64{100, 200} {
		if links[components.DeploymentPageURL(id)] != string(components.JumpDeployment) {
			t.Errorf("non-Admin missing deployment %d on alpha-box; got %v", id, links)
		}
	}

	w = httptest.NewRecorder()
	app.handleShellSearch(w, htmxGet("/shell/search?q=203.0.113"))
	if links := jumpLinks(w.Body.String()); len(links) != 0 {
		t.Errorf("non-Admin address search must find nothing; got %v", links)
	}
}

func TestShellSearch_FindsGamesConfigsDeploymentsByName(t *testing.T) {
	_, mux := newShellFixture(t)
	body := serve(mux, htmxGet("/shell/search?q=HARD")).Body.String()
	links := jumpLinks(body)
	want := map[string]string{
		components.ConfigPageURL(2, 20):   string(components.JumpConfig),
		components.DeploymentPageURL(200): string(components.JumpDeployment),
		components.DeploymentPageURL(201): string(components.JumpDeployment),
	}
	for url, kind := range want {
		if links[url] != kind {
			t.Errorf("missing %s result %s; got %v", kind, url, links)
		}
	}
	if len(links) != len(want) {
		t.Errorf("unexpected extra results: %v", links)
	}
	if !strings.Contains(body, "Hardcore on zeta-box") {
		t.Errorf("deployment should be named \"<config> on <server>\": %s", body)
	}

	links = jumpLinks(serve(mux, htmxGet("/shell/search?q=valh")).Body.String())
	if links[components.GamePageURL(2)] != string(components.JumpGame) {
		t.Errorf("game search missed Valheim: %v", links)
	}
}

func TestShellSearch_PlainSubmitOpensFirstMatch(t *testing.T) {
	_, mux := newShellFixture(t)
	w := serve(mux, httptest.NewRequest(http.MethodGet, "/shell/search?q=valheim", nil))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != components.GamePageURL(2) {
		t.Errorf("plain submit = %d -> %q, want 303 -> %s", w.Code, w.Header().Get("Location"), components.GamePageURL(2))
	}
	w = serve(mux, httptest.NewRequest(http.MethodGet, "/shell/search?q=nothing-matches", nil))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != components.GamesTreeURL("") {
		t.Errorf("no-match submit = %d -> %q, want 303 -> /games", w.Code, w.Header().Get("Location"))
	}
}

func TestShellSearch_EmptyQueryRendersNothing(t *testing.T) {
	_, mux := newShellFixture(t)
	w := serve(mux, htmxGet("/shell/search?q=+"))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "" {
		t.Errorf("empty query = %d %q, want 200 and empty body", w.Code, w.Body.String())
	}
}

var oobBadgeRe = regexp.MustCompile(`<span id="nav-badge-([a-z]+)" hx-swap-oob="true">\s*(?:<span class="badge badge-sm badge-error"[^>]*>(\d+)</span>)?\s*</span>`)

func oobBadges(t *testing.T, body string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range oobBadgeRe.FindAllStringSubmatch(body, -1) {
		out[m[1]] = m[2]
	}
	if len(out) != 5 {
		t.Fatalf("want 5 out-of-band badge slots, got %v in:\n%s", out, body)
	}
	return out
}

func TestShellStatus_AdminCountsAndBadges(t *testing.T) {
	_, mux := newShellFixture(t)
	w := serve(mux, htmxGet("/shell/status"))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /shell/status = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"1 running", "1 crashed", `href="/games?filter=running"`, `href="/games?filter=attention"`} {
		if !strings.Contains(body, want) {
			t.Errorf("status fragment missing %q:\n%s", want, body)
		}
	}
	want := map[string]string{"games": "1", "activity": "1", "backups": "1", "servers": "1", "workshop": ""}
	got := oobBadges(t, body)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("badge %s = %q, want %q", k, got[k], v)
		}
	}
}

func TestShellStatus_NonAdminHasNoServersBadge(t *testing.T) {
	app, _ := newShellFixture(t)
	w := httptest.NewRecorder()
	app.handleShellStatus(w, htmxGet("/shell/status"))
	got := oobBadges(t, w.Body.String())
	if got["servers"] != "" {
		t.Errorf("non-Admin Servers badge = %q, want none", got["servers"])
	}
	if got["games"] != "1" {
		t.Errorf("non-Admin Games badge = %q, want 1", got["games"])
	}
}

func TestAssembleShellStatus_BadgeRules(t *testing.T) {
	deployments := []*manmanpb.ServerGameConfig{
		{ServerGameConfigId: 1}, {ServerGameConfigId: 2}, {ServerGameConfigId: 3},
		{ServerGameConfigId: 4}, {ServerGameConfigId: 5},
	}
	sessions := []*manmanpb.Session{
		{SessionId: 10, ServerGameConfigId: 1, Status: "running", StartedAt: 50},
		// Latest session wins: crashed earlier, running now.
		{SessionId: 20, ServerGameConfigId: 2, Status: "crashed", StartedAt: 10},
		{SessionId: 21, ServerGameConfigId: 2, Status: "running", StartedAt: 20},
		{SessionId: 30, ServerGameConfigId: 3, Status: "crashed", StartedAt: 20},
		{SessionId: 40, ServerGameConfigId: 4, Status: "lost", StartedAt: 20},
		{SessionId: 50, ServerGameConfigId: 5, Status: "stopped", StartedAt: 20},
	}
	crashed := []*manmanpb.Session{
		{SessionId: 1, Status: "crashed", StartedAt: shellTestToday - 86400, EndedAt: shellTestToday + 1}, // ended today
		{SessionId: 2, Status: "crashed", StartedAt: shellTestToday + 5},                                  // no end yet, started today
		{SessionId: 3, Status: "crashed", StartedAt: shellTestToday - 86400, EndedAt: shellTestToday - 1}, // yesterday
		{SessionId: 4, Status: "stopped", StartedAt: shellTestToday + 5, EndedAt: shellTestToday + 6},     // not a crash
	}
	backups := []*manmanpb.Backup{
		{BackupId: 1, Status: "failed", CreatedAt: shellTestToday},
		{BackupId: 2, Status: "failed", CreatedAt: shellTestToday - 1},
		{BackupId: 3, Status: "completed", CreatedAt: shellTestToday + 10},
	}
	servers := []*manmanpb.Server{
		{ServerId: 1, Status: "offline"}, {ServerId: 2, Status: "offline"}, {ServerId: 3, Status: "online"},
	}

	got := assembleShellStatus(shellTestNow, true, deployments, sessions, crashed, backups, servers)
	want := components.ShellStatus{
		RunningDeployments: 2,
		CrashedDeployments: 2,
		CrashedSessions:    2,
		FailedBackupRuns:   1,
		OfflineHosts:       2,
		ShowServers:        true,
	}
	if got != want {
		t.Errorf("Admin status = %+v, want %+v", got, want)
	}

	got = assembleShellStatus(shellTestNow, false, deployments, sessions, crashed, backups, servers)
	if got.ShowServers || got.OfflineHosts != 0 {
		t.Errorf("non-Admin must get no Servers badge: %+v", got)
	}
}
