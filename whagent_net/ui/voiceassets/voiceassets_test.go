package voiceassets

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/whale-net/everything/whagent_net/ui/components"
)

func TestVoiceAssetsHandlerServesJavaScriptModules(t *testing.T) {
	handler := Handler()
	for _, name := range []string{"audio_store.js", "auto_stop.js", "level_source.js", "player.js", "recorder.js", "signout.js"} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/"+name, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET /%s status = %d, want 200", name, rec.Code)
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, "text/javascript") {
				t.Errorf("GET /%s Content-Type = %q, want JavaScript", name, ct)
			}
			if rec.Body.Len() == 0 {
				t.Errorf("GET /%s returned an empty body", name)
			}
			if !strings.Contains(rec.Body.String(), "export ") {
				t.Errorf("GET /%s body does not look like an ES module", name)
			}
			etag := rec.Header().Get("ETag")
			if etag == "" {
				t.Errorf("GET /%s missing ETag for cache revalidation", name)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
				t.Errorf("GET /%s Cache-Control = %q, want no-cache", name, cc)
			}

			revalidate := httptest.NewRequest(http.MethodGet, "/"+name, nil)
			revalidate.Header.Set("If-None-Match", etag)
			rec2 := httptest.NewRecorder()
			handler.ServeHTTP(rec2, revalidate)
			if rec2.Code != http.StatusNotModified {
				t.Errorf("revalidated GET /%s status = %d, want 304", name, rec2.Code)
			}
		})
	}
}

func TestVoiceAssetsHandlerRejectsMissingOrNonGET(t *testing.T) {
	handler := Handler()

	missing := httptest.NewRequest(http.MethodGet, "/does_not_exist.js", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, missing)
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing asset status = %d, want 404", rec.Code)
	}

	nested := httptest.NewRequest(http.MethodGet, "/../voiceassets/audio_store.js", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, nested)
	if rec.Code != http.StatusNotFound {
		t.Errorf("nested path status = %d, want 404", rec.Code)
	}

	post := httptest.NewRequest(http.MethodPost, "/audio_store.js", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, post)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestLayoutIncludesVoiceSignOutModuleAndUserKey(t *testing.T) {
	var buf strings.Builder
	data := components.LayoutData{
		Title:   "whagent-net",
		UserKey: "https://issuer.example|alice",
	}
	if err := components.Layout(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("Layout render failed: %v", err)
	}
	body := buf.String()

	if !strings.Contains(body, `/static/voice/signout.js`) {
		t.Errorf("layout must include the voice signout module, got %q", body)
	}
	if !strings.Contains(body, `id="voice-user-key"`) {
		t.Errorf("layout must expose the voice user key element")
	}
	if !strings.Contains(body, `data-voice-user-key="https://issuer.example|alice"`) {
		t.Errorf("layout must carry the user key in data-voice-user-key, got %q", body)
	}

	var signedOut strings.Builder
	if err := components.Layout(components.LayoutData{Title: "whagent-net"}).Render(context.Background(), &signedOut); err != nil {
		t.Fatalf("Layout render failed: %v", err)
	}
	if strings.Contains(signedOut.String(), `id="voice-user-key"`) {
		t.Errorf("signed-out layout must not expose a voice user key")
	}
	if !strings.Contains(signedOut.String(), `/static/voice/signout.js`) {
		t.Errorf("sign-out module should still load when signed out")
	}
}
