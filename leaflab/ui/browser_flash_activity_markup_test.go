package main

import (
	"regexp"
	"strings"
	"testing"
)

// The activity indicator stays hidden until a step runs, keeps its spinner and
// bar hidden for owner prompts, and carries the do-not-close warning hidden.
func TestBrowserFlashActivityMarkup(t *testing.T) {
	body := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String()
	region := regexp.MustCompile(`(?s)<div id="browser-flash-activity" hidden>(.*?)<div id="browser-flash-return" hidden>`).FindStringSubmatch(body)
	if region == nil {
		t.Fatal("activity region is missing or not hidden by default")
	}
	for _, want := range []string{
		`id="browser-flash-activity-step" role="status" aria-live="polite"`,
		`<div id="browser-flash-activity-spinner" hidden>`,
		`class="loading loading-spinner loading-sm"`,
		`<div id="browser-flash-progress-wrap" hidden>`,
		`<progress id="browser-flash-progress" class="progress progress-primary">`,
		`id="browser-flash-activity-percent"`,
		`<p id="browser-flash-activity-warning" hidden>Do not close this page, unplug the board or let the computer sleep until this finishes.</p>`,
	} {
		if !strings.Contains(region[1], want) {
			t.Errorf("activity region missing %q", want)
		}
	}
	if strings.Contains(region[1], "style=") || strings.Contains(region[1], "<script") {
		t.Error("activity region uses inline style or script; CSP forbids both")
	}
	if strings.Contains(region[1], "w-full") {
		t.Error("activity region uses a utility class that the vendored daisyUI CSS does not provide")
	}
}
