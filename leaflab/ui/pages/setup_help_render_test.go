package pages

import (
	"regexp"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/ui/components"
)

func TestSetupHelpPageWarningAndNoSecretInputs(t *testing.T) {
	body := renderPage(t, SetupHelpPage(SetupHelpPageData{
		Title:   "Setup help",
		User:    &components.LayoutData{Title: "Setup help"},
		CanSend: true,
	}))
	for _, want := range []string{
		"Anything you type here is stored.",
		"Never type passwords, Wi-Fi keys, device secrets or enrolment codes.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing warning %q: %s", want, body)
		}
	}
	if strings.Contains(body, `type="password"`) {
		t.Errorf("page asks for a password: %s", body)
	}
	start := strings.Index(body, `id="setup-help-form"`)
	if start < 0 {
		t.Fatalf("page has no send form: %s", body)
	}
	end := strings.Index(body[start:], "</form>")
	if end < 0 {
		t.Fatalf("send form is not closed: %s", body)
	}
	form := body[start : start+end]
	if strings.Count(form, "<textarea") != 1 {
		t.Errorf("send form has %d textareas, want 1: %s", strings.Count(form, "<textarea"), form)
	}
	for _, forbidden := range []string{`name="password"`, `name="wifi`, `name="enrol`, `name="secret`} {
		if strings.Contains(form, forbidden) {
			t.Errorf("send form asks for secret field %q: %s", forbidden, form)
		}
	}
}

func TestSetupHelpMessageTextEscapesOutputAndOnlyLinksHTTP(t *testing.T) {
	text := `<script>alert('x')</script> <img src=x onerror=alert(1)> javascript:alert(1) data:text/html,hi ftp://example.test/file https://example.test/guide?x=1&y=2 http://example.test/two.`
	body := renderPage(t, SetupHelpConversation(SetupHelpPageData{
		Messages: []SetupHelpMessage{{Role: "assistant", Text: text}},
	}))

	for _, raw := range []string{"<script>alert", "<img src=x", `href="javascript:`, `href="data:`, `href="ftp://`} {
		if strings.Contains(body, raw) {
			t.Errorf("model output rendered unsafe %q: %s", raw, body)
		}
	}
	for _, escaped := range []string{"&lt;script&gt;", "javascript:alert(1)", "data:text/html,hi"} {
		if !strings.Contains(body, escaped) {
			t.Errorf("model output missing escaped text %q: %s", escaped, body)
		}
	}

	hrefs := regexp.MustCompile(`href="([^"]+)"`).FindAllStringSubmatch(body, -1)
	if len(hrefs) != 2 {
		t.Fatalf("rendered %d links, want 2 (http and https only): %s", len(hrefs), body)
	}
	for _, match := range hrefs {
		href := match[1]
		if !strings.HasPrefix(href, "https://") && !strings.HasPrefix(href, "http://") {
			t.Errorf("link href %q is not http/https: %s", href, body)
		}
		if strings.HasSuffix(href, ".") {
			t.Errorf("link href %q kept sentence punctuation: %s", href, body)
		}
	}
	if !strings.Contains(body, "https://example.test/guide?x=1&amp;y=2") {
		t.Errorf("https link not rendered with escaped query text: %s", body)
	}
	if !strings.Contains(body, "http://example.test/two") {
		t.Errorf("http link not rendered: %s", body)
	}
	if strings.Contains(body, `href="http://example.test/two."`) {
		t.Errorf("trailing sentence period was included in href: %s", body)
	}
	if !strings.Contains(body, `target="_blank"`) || !strings.Contains(body, `rel="noopener noreferrer"`) {
		t.Errorf("rendered links lack safe target/rel attributes: %s", body)
	}
}

func TestSetupHelpLinksGatedByFeatureFlagOnFlashPage(t *testing.T) {
	off := renderPage(t, BrowserFlashPage(BrowserFlashPageData{
		Title:         "Flash a board",
		ShowSetupHelp: false,
	}))
	if strings.Contains(off, `href="/help/setup"`) {
		t.Errorf("flash page offers setup help while switched off: %s", off)
	}

	on := renderPage(t, BrowserFlashPage(BrowserFlashPageData{
		Title:         "Flash a board",
		ShowSetupHelp: true,
	}))
	if !strings.Contains(on, `href="/help/setup"`) {
		t.Errorf("flash page has no setup help link while switched on: %s", on)
	}
}
