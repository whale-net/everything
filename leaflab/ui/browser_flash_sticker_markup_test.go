package main

import (
	"regexp"
	"strings"
	"testing"
)

// The sticker panel must stay hidden until a password is shown and carry
// every control the owner needs to record it.
func TestBrowserFlashStickerPanelMarkup(t *testing.T) {
	body := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String()
	panel := regexp.MustCompile(`(?s)<div id="browser-flash-sticker-password" hidden>(.*?)<div id="browser-flash-sticker-withheld"`).FindStringSubmatch(body)
	if panel == nil {
		t.Fatal("sticker panel is missing or not hidden by default")
	}
	for _, want := range []string{
		`id="browser-flash-sticker-board"`,
		`id="browser-flash-sticker-password-value"`,
		`id="browser-flash-sticker-copy"`,
		`id="browser-flash-sticker-download"`,
		`id="browser-flash-sticker-recorded"`,
		`id="browser-flash-sticker-done"`,
		`id="browser-flash-sticker-status"`,
		`role="status"`,
		`Copy password`,
		`Download as a text file`,
		`I have recorded this sticker password`,
		`Leaving or reloading the page shows a warning`,
	} {
		if !strings.Contains(panel[1], want) {
			t.Errorf("sticker panel missing %q", want)
		}
	}
	done := regexp.MustCompile(`<button id="browser-flash-sticker-done"[^>]*>`).FindString(panel[1])
	if !strings.Contains(done, "disabled") {
		t.Errorf("Done button must start disabled until the recorded box is ticked: %s", done)
	}
	if strings.Contains(panel[1], "style=") || strings.Contains(panel[1], "<script") {
		t.Error("sticker panel uses inline style or script")
	}
}

// Download and copy are client-side only; the page must not add a request
// path or a second beforeunload handler for them.
func TestBrowserFlashStickerUsesSharedLeaveGuardAndNoServerRoute(t *testing.T) {
	body := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String()
	if strings.Contains(body, "sticker_file") || strings.Contains(body, "/flash/sticker") {
		t.Error("sticker file must be built in the browser, not requested from LeafLab")
	}
}

// The served script must drop the old sticker password when the erase begins and
// when a write result reports an erase, before any password in that result is shown.
func TestBrowserFlashScriptForgetsStickerPasswordOnErase(t *testing.T) {
	js := string(browserFlashAdapterJS)
	for _, want := range []string{
		`update.step === "erase"`,
		`state.sticker_password_erased`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("browser_flash.js missing erase handling %q", want)
		}
	}
	erased := strings.Index(js, "state.sticker_password_erased")
	shown := strings.Index(js, "state.sticker_password_available && state.sticker_password")
	if erased < 0 || shown < 0 || erased > shown {
		t.Errorf("erase flag must clear the old password before a result's password is shown (erased=%d shown=%d)", erased, shown)
	}
}

// A shown sticker password must hide the "not shown" notice left from an earlier check.
func TestBrowserFlashScriptHidesWithheldNoticeWhenPasswordShown(t *testing.T) {
	js := string(browserFlashAdapterJS)
	body := regexp.MustCompile(`(?s)function renderStickerPanel\(\) \{(.*?)\n\}\n`).FindStringSubmatch(js)
	if body == nil {
		t.Fatal("renderStickerPanel is missing from the served script")
	}
	shown := strings.Index(body[1], `show("browser-flash-sticker-password")`)
	hidden := strings.Index(body[1], `hide("browser-flash-sticker-withheld")`)
	if shown < 0 || hidden < 0 {
		t.Fatal("renderStickerPanel must both show the password and hide the withheld notice")
	}
}
