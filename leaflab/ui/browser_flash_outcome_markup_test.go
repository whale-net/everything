package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The outcome panel stays hidden until a connect or flash ends, and its retry
// button starts hidden and disabled so only a stalled or failed ending enables it.
func TestBrowserFlashOutcomeMarkup(t *testing.T) {
	body := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String()
	region := regexp.MustCompile(`(?s)<div id="browser-flash-outcome" hidden>(.*?)<div id="browser-flash-activity" hidden>`).FindStringSubmatch(body)
	if region == nil {
		t.Fatal("outcome region is missing or not hidden by default")
	}
	for _, want := range []string{
		`id="browser-flash-outcome-alert"`,
		`id="browser-flash-outcome-headline"`,
		`id="browser-flash-outcome-reason"`,
		`id="browser-flash-outcome-safety"`,
		`id="browser-flash-outcome-next"`,
		`<div id="browser-flash-outcome-retry-wrap" hidden>`,
		`<button id="browser-flash-outcome-retry" type="button" class="btn btn-primary" disabled="disabled">`,
	} {
		if !strings.Contains(region[1], want) {
			t.Errorf("outcome region missing %q", want)
		}
	}
	if strings.Contains(region[1], "<script") || strings.Contains(region[1], "style=") {
		t.Error("outcome region uses inline style or script; CSP forbids both")
	}
}

// daisyUI's .btn display overrides the hidden attribute, so the script must hide
// the retry wrapper rather than the button.
func TestBrowserFlashOutcomeRetryHiddenViaWrapper(t *testing.T) {
	js := string(browserFlashAdapterJS)
	body := regexp.MustCompile(`(?s)function renderOutcomeView\(outcome\) \{(.*?)\n\}\n`).FindStringSubmatch(js)
	if body == nil {
		t.Fatal("renderOutcomeView is missing from the served script")
	}
	if !strings.Contains(body[1], `retryWrap.hidden = !outcome.retry`) {
		t.Error("renderOutcomeView must hide the retry wrapper for a non-retryable outcome")
	}
	if strings.Contains(body[1], "retry.hidden") {
		t.Error("renderOutcomeView must not set hidden on the .btn retry button")
	}
}

// The headless repro fixture must carry the same retry wrapper as the templ, or
// its stalled-outcome runs never reveal Try again. Both sides are compared after
// dropping whitespace between tags.
func TestBrowserFlashReproFixtureRetryMatchesTempl(t *testing.T) {
	rendered := compactOutcomeMarkupForPin(getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String())
	wrap := regexp.MustCompile(`<div id="browser-flash-outcome-retry-wrap" hidden>.*?</button></div></div>`).FindString(rendered)
	if wrap == "" {
		t.Fatal("templ no longer renders the outcome retry wrapper")
	}
	srcdir := os.Getenv("TEST_SRCDIR")
	workspace := os.Getenv("TEST_WORKSPACE")
	if srcdir == "" || workspace == "" {
		t.Fatal("TEST_SRCDIR and TEST_WORKSPACE must be set; run this test with bazel test")
	}
	fixture, err := os.ReadFile(filepath.Join(srcdir, workspace, "leaflab", "browserflash", "repro", "page.html"))
	if err != nil {
		t.Fatalf("read repro fixture: %v", err)
	}
	if !strings.Contains(compactOutcomeMarkupForPin(string(fixture)), wrap) {
		t.Errorf("repro page.html retry block drifted from templ; want %q", wrap)
	}
}

func compactOutcomeMarkupForPin(s string) string {
	return regexp.MustCompile(`>\s+<`).ReplaceAllString(s, "><")
}
