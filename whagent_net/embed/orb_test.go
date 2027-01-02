package embed

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/whale-net/everything/whagent_net/conversation"
)

// TestOrbGating checks that Orb renders the button only for a signed-in user
// the host includes, and that rendering it makes no whagent call.
func TestOrbGating(t *testing.T) {
	cases := []struct {
		name     string
		signedIn bool
		include  func(*http.Request) bool
		wantOrb  bool
	}{
		{name: "signed in renders the orb", signedIn: true, wantOrb: true},
		{name: "signed out renders nothing", signedIn: false, wantOrb: false},
		{
			name:     "excluded page renders nothing",
			signedIn: true,
			include:  func(*http.Request) bool { return false },
			wantOrb:  false,
		},
		{
			name:     "included page renders the orb",
			signedIn: true,
			include:  func(*http.Request) bool { return true },
			wantOrb:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := conversation.NewFakeWhagent()
			opts := orbMountOptions(fake)
			opts.Include = tc.include
			if !tc.signedIn {
				opts.CurrentUser = func(*http.Request) (conversation.User, bool) { return conversation.User{}, false }
			}
			a, err := Mount(http.NewServeMux(), opts)
			if err != nil {
				t.Fatalf("Mount: %v", err)
			}
			r := httptest.NewRequest(http.MethodGet, "/host/page", nil)
			var buf bytes.Buffer
			if err := a.Orb(r).Render(r.Context(), &buf); err != nil {
				t.Fatalf("Render: %v", err)
			}
			out := buf.String()

			if !tc.wantOrb {
				if out != "" {
					t.Errorf("Orb rendered %d bytes; want none", len(out))
				}
			} else {
				for _, want := range []string{
					`class="wa-orb-button"`,
					`hx-get="/assistant/panel"`,
					`hx-target="#wa-orb-panel"`,
					`id="wa-orb-panel"`,
				} {
					if !strings.Contains(out, want) {
						t.Errorf("Orb lacks %s", want)
					}
				}
			}
			orbMountNoWhagentCalls(t, fake)
		})
	}
}

// TestOrbOpenAttrsTargetPanel checks that a host control opens the same panel
// the floating button does.
func TestOrbOpenAttrsTargetPanel(t *testing.T) {
	a, err := Mount(http.NewServeMux(), orbMountOptions(conversation.NewFakeWhagent()))
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	attrs := a.OpenAttrs()
	if got := attrs["hx-get"]; got != "/assistant/panel" {
		t.Errorf("hx-get = %v; want /assistant/panel", got)
	}
	if got := attrs["hx-target"]; got != "#wa-orb-panel" {
		t.Errorf("hx-target = %v; want #wa-orb-panel", got)
	}
}
