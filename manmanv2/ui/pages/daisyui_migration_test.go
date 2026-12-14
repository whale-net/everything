package pages

import (
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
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
// Also guarded: the Danger Zone sections (sgc_detail/game_detail/
// workshop_addon_detail/workshop_library_detail) deliberately did NOT
// adopt htmxui.Confirm -- collapsing their existing Alpine x-show
// click-to-reveal-then-confirm gate into Confirm's always-visible
// single-submit shape would itself be an observable behavior change,
// which FR7 forbids (see be60c947's commit message and each file's
// Danger Zone comment). TestWorkshopAddonDetail_DangerZoneKeepsAlpineGate
// proves that documented decision continues to hold: the x-show/@click
// gate must still wire to the restyled buttons, not have been silently
// dropped or migrated to Confirm's shape.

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

// --- workshop_addon_detail.templ: Danger Zone keeps its Alpine gate -------
//
// FR7: collapsing the existing click-to-reveal-then-confirm Alpine gate
// into htmxui.Confirm's always-visible single-submit shape would be an
// observable behavior change, so this migration deliberately left it in
// place (only chrome restyled). This guards that decision continues to
// hold -- a regression that dropped the x-show/@click directives (whether
// by accident or by "helpfully" migrating to Confirm) would ship a
// destructive action with no confirmation step.
func TestWorkshopAddonDetail_DangerZoneKeepsAlpineGate(t *testing.T) {
	addon := &manmanpb.WorkshopAddon{AddonId: 99, Name: "Test Addon"}
	data := WorkshopAddonDetailPageData{
		Layout: components.LayoutData{Title: "Addon"},
		Addon:  addon,
	}
	body := renderPage(t, WorkshopAddonDetail(data))

	if !strings.Contains(body, `<button x-show="!confirmDelete" @click="confirmDelete = true" class="btn btn-error">Delete Addon</button>`) {
		t.Errorf("expected the reveal button to keep its Alpine x-show/@click gate, got %q", body)
	}
	if !strings.Contains(body, `<div x-show="confirmDelete" x-cloak class="flex gap-2 items-center">`) {
		t.Errorf("expected the confirm panel to keep x-show/x-cloak gating, got %q", body)
	}
	if !strings.Contains(body, `<form method="POST" action="/workshop/delete-addon" class="inline">`) {
		t.Errorf("expected the delete form's method/action preserved, got %q", body)
	}
	if !strings.Contains(body, `<input type="hidden" name="addon_id" value="99">`) {
		t.Errorf("expected the addon_id hidden input preserved, got %q", body)
	}
	// No htmxui.Confirm markup (it renders a fixed "Type X to confirm" /
	// override-checkbox shape this page never had) should have crept in.
	if strings.Contains(body, "confirm-override") || strings.Contains(body, `type="checkbox" name="confirm_override"`) {
		t.Errorf("expected no htmxui.Confirm override-checkbox markup on this page, got %q", body)
	}
}
