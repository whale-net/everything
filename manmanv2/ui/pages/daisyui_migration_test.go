package pages

import (
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// This file guards issue #1008's per-screen daisyUI/htmxui migration (FR4,
// FR7): nothing pre-existing rendered manmanv2/ui/pages at all -- there was
// no //manmanv2/ui/pages go_test target before this file -- so a regression
// in the migrated markup (a dropped hx-* attribute, a mismapped badge/button
// colour variant, a lost Alpine confirm-gate directive) would have compiled
// cleanly and shipped silently.
//
// Two migration shapes carry real regression risk here, both exercised
// below:
//
//  1. hx-* attributes that moved from literal HTML onto htmxui.Button's
//     `attrs templ.Attributes` escape hatch. templ.Attributes is a map, so
//     RenderAttributes emits keys in sorted order (see a-h/templ's
//     runtime.go Items()); a mutation that dropped or renamed a key would
//     silently stop reaching the rendered attribute.
//  2. The state -> htmxui.BadgeVariant colour mapping
//     (statusBadgeVariant) that replaced the old
//     badgeClasses/buttonStyleClass switches. A regression that remapped
//     e.g. "danger" onto a neutral/success colour is a silent operator-
//     facing defect (FR7's explicit "do not silently re-map a danger
//     state to a neutral badge" rule) with no compile-time signal.
//
// Also guarded: the Danger Zone sections (sgc_detail/game_detail) deliberately did NOT
// adopt htmxui.Confirm -- collapsing their existing Alpine x-show
// click-to-reveal-then-confirm gate into Confirm's always-visible
// single-submit shape would itself be an observable behavior change,
// which FR7 forbids (see be60c947's commit message and each file's
// Danger Zone comment).

func renderPage(t *testing.T, c templ.Component) string {
	t.Helper()
	var buf strings.Builder
	if err := c.Render(context.Background(), &buf); err != nil {
		t.Fatalf("render failed: %v", err)
	}
	return buf.String()
}

// --- servers.templ / server_detail.templ ------------------------------
//
// Both pages were retired by #2372 (superseded by /infrastructure); their
// daisyUI-migration regression tests (TestServers_StatusBadgeVariantsAndViewButton,
// TestServerDetail_StartSessionButtonPreservesHxWiring) were removed along
// with the pages themselves. formatTime, previously defined alongside
// server_detail.templ, moved to helpers.go since session_detail.templ and
// workshop_cache.templ still use it.

// --- workshop_addon_detail.templ: delete still confirms first -------------
//
// The addon page moved into the workspace shell and its delete became an
// htmx post; it must still ask before deleting.
func TestWorkshopAddonDetail_DeleteConfirmsFirst(t *testing.T) {
	addon := &manmanpb.WorkshopAddon{AddonId: 99, Name: "Test Addon"}
	body := renderPage(t, WorkshopAddonDetail(WorkshopAddonDetailPageData{Addon: addon}))

	if !strings.Contains(body, `hx-post="/workshop/delete-addon"`) {
		t.Fatalf("expected the delete form to post to /workshop/delete-addon, got %q", body)
	}
	i := strings.Index(body, `action="/workshop/delete-addon"`)
	form := body[strings.LastIndex(body[:i], "<form"):]
	form = form[:strings.Index(form, "</form>")]
	if !strings.Contains(form, `hx-confirm="Delete Test Addon?`) {
		t.Errorf("expected the delete form to confirm first, got %q", form)
	}
	if !strings.Contains(form, `<input type="hidden" name="addon_id" value="99">`) {
		t.Errorf("expected the addon_id hidden input, got %q", form)
	}
}
