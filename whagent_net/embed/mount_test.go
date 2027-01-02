package embed

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/whale-net/everything/whagent_net/conversation"
)

// orbMountOptions is a signed-in host over fake whagent, with a standing notice.
func orbMountOptions(fake *conversation.FakeWhagent) Options {
	return Options{
		PathPrefix:   "/assistant",
		Conversation: conversation.NewClientWithRPC(fake, conversation.Config{}),
		CurrentUser: func(*http.Request) (conversation.User, bool) {
			return conversation.User{ID: "user-1", Issuer: "https://issuer.example", Subject: "subject-1"}, true
		},
		StandingNotice: "Replies are drafts.",
	}
}

// orbMountNoWhagentCalls fails t if any RPC the fake counts was called.
func orbMountNoWhagentCalls(t *testing.T, fake *conversation.FakeWhagent) {
	t.Helper()
	for _, method := range []string{"StartSession", "SendTurn", "GetSession", "ReadTranscript"} {
		if n := fake.Calls(method); n != 0 {
			t.Errorf("%s called %d times; want 0", method, n)
		}
	}
}

// TestOrbMountValidation checks that Mount refuses options it cannot serve.
func TestOrbMountValidation(t *testing.T) {
	cases := []struct {
		name    string
		prefix  string
		noConv  bool
		noUser  bool
		wantErr bool
	}{
		{name: "valid prefix", prefix: "/assistant"},
		{name: "empty prefix", prefix: "", wantErr: true},
		{name: "prefix without leading slash", prefix: "assistant", wantErr: true},
		{name: "prefix with trailing slash", prefix: "/assistant/", wantErr: true},
		{name: "root prefix", prefix: "/", wantErr: true},
		{name: "nil conversation client", prefix: "/assistant", noConv: true, wantErr: true},
		{name: "nil CurrentUser hook", prefix: "/assistant", noUser: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := orbMountOptions(conversation.NewFakeWhagent())
			opts.PathPrefix = tc.prefix
			if tc.noConv {
				opts.Conversation = nil
			}
			if tc.noUser {
				opts.CurrentUser = nil
			}
			a, err := Mount(http.NewServeMux(), opts)
			if tc.wantErr {
				if err == nil || a != nil {
					t.Errorf("Mount err = %v, Assistant nil = %t; want error and nil", err, a == nil)
				}
				return
			}
			if err != nil || a == nil {
				t.Fatalf("Mount err = %v, Assistant nil = %t; want success", err, a == nil)
			}
		})
	}
}

// TestOrbPanelRoute checks the panel shell: served to a signed-in user the
// host includes, refused otherwise, and escaping the standing notice.
func TestOrbPanelRoute(t *testing.T) {
	cases := []struct {
		name     string
		signedIn bool
		include  func(*http.Request) bool
		notice   string
		wantCode int
		wantBody []string
		noBody   []string
	}{
		{
			name:     "signed in gets the shell with the notice",
			signedIn: true,
			notice:   "Replies are drafts.",
			wantCode: http.StatusOK,
			wantBody: []string{
				`class="wa-orb-panel"`,
				`aria-label="Assistant"`,
				`hx-get="/assistant/panel/close"`,
				`Replies are drafts.`,
			},
		},
		{
			name:     "empty notice renders none",
			signedIn: true,
			wantCode: http.StatusOK,
			noBody:   []string{`wa-orb-notice`},
		},
		{
			name:     "standing notice is escaped",
			signedIn: true,
			notice:   `<script>x()</script>`,
			wantCode: http.StatusOK,
			wantBody: []string{`&lt;script&gt;x()&lt;/script&gt;`},
			noBody:   []string{`<script>x()`},
		},
		{
			name:     "signed out refused",
			signedIn: false,
			wantCode: http.StatusNotFound,
			noBody:   []string{`wa-orb-panel`},
		},
		{
			name:     "excluded page refused",
			signedIn: true,
			include:  func(*http.Request) bool { return false },
			wantCode: http.StatusNotFound,
			noBody:   []string{`wa-orb-panel`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := conversation.NewFakeWhagent()
			opts := orbMountOptions(fake)
			opts.Include = tc.include
			opts.StandingNotice = tc.notice
			if !tc.signedIn {
				opts.CurrentUser = func(*http.Request) (conversation.User, bool) { return conversation.User{}, false }
			}
			mux := http.NewServeMux()
			if _, err := Mount(mux, opts); err != nil {
				t.Fatalf("Mount: %v", err)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assistant/panel", nil))

			if rec.Code != tc.wantCode {
				t.Fatalf("status %d; want %d", rec.Code, tc.wantCode)
			}
			body := rec.Body.String()
			for _, want := range tc.wantBody {
				if !strings.Contains(body, want) {
					t.Errorf("panel lacks %s", want)
				}
			}
			for _, no := range tc.noBody {
				if strings.Contains(body, no) {
					t.Errorf("panel contains %s; want none", no)
				}
			}
			if tc.wantCode == http.StatusOK && rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q; want no-store", rec.Header().Get("Cache-Control"))
			}
			orbMountNoWhagentCalls(t, fake)
		})
	}
}

// TestOrbCloseRoute checks that close empties the panel for an allowed user
// and is refused for everyone else, with no whagent call either way.
func TestOrbCloseRoute(t *testing.T) {
	cases := []struct {
		name     string
		signedIn bool
		include  func(*http.Request) bool
		wantCode int
	}{
		{name: "signed in closes the panel", signedIn: true, wantCode: http.StatusOK},
		{name: "signed out refused", signedIn: false, wantCode: http.StatusNotFound},
		{
			name:     "excluded page refused",
			signedIn: true,
			include:  func(*http.Request) bool { return false },
			wantCode: http.StatusNotFound,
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
			mux := http.NewServeMux()
			if _, err := Mount(mux, opts); err != nil {
				t.Fatalf("Mount: %v", err)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assistant/panel/close", nil))

			if rec.Code != tc.wantCode {
				t.Fatalf("status %d; want %d", rec.Code, tc.wantCode)
			}
			if tc.wantCode == http.StatusOK {
				if rec.Body.Len() != 0 {
					t.Errorf("close body %d bytes; want empty", rec.Body.Len())
				}
				if rec.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("Cache-Control = %q; want no-store", rec.Header().Get("Cache-Control"))
				}
			}
			orbMountNoWhagentCalls(t, fake)
		})
	}
}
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
