package pages

import (
	"bytes"
	"context"
	"strings"
	"testing"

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

func TestServersSummary_CountsOnlineOfflineDraining(t *testing.T) {
	hosts := []*InfrastructureHost{
		{Server: &manmanpb.Server{Status: "online"}},
		{Server: &manmanpb.Server{Status: "online", DrainState: "draining"}},
		{Server: &manmanpb.Server{Status: "offline", DrainState: "drained"}},
		{Server: &manmanpb.Server{}},
	}
	got := serversSummary(hosts)
	want := ServersSummary{Online: 2, Draining: 1, Offline: 2}
	if got != want {
		t.Errorf("serversSummary = %+v, want %+v", got, want)
	}
}

func TestServerStatusLabel_EmptyIsUnknown(t *testing.T) {
	if got := serverStatusLabel(""); got != "unknown" {
		t.Errorf("serverStatusLabel(\"\") = %q, want unknown", got)
	}
	if got := serverStatusLabel("online"); got != "online" {
		t.Errorf("serverStatusLabel(online) = %q", got)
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

func TestServerManagePane_FormsTargetInfrastructureRoutes(t *testing.T) {
	host := &InfrastructureHost{Server: &manmanpb.Server{ServerId: 9, Name: "h9", Status: "online"}}
	html := renderServersComponent(t, serverManagePane(host))
	for _, want := range []string{
		`action="/infrastructure/9/drain"`,
		`action="/infrastructure/9/update-address"`,
		`id="server-data-left"`,
		`href="/servers"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("manage pane missing %q", want)
		}
	}
}
