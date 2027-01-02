package pages

import (
	"strings"
	"testing"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// TestSharing_RendersBothDirections covers the sharing page's two lists with
// their names, view-only badges, dates and in-place remove/withdraw forms.
func TestSharing_RendersBothDirections(t *testing.T) {
	body := renderPage(t, Sharing(layoutData(), SharingData{
		SharedWithMe: []SharedWithMeRow{{
			BoardShareID: 11, BoardID: 5, BoardName: "Mint Hill",
			OwnerDisplayName: "Alice", ViewOnly: true, Since: "2026-05-04",
		}},
		SharedByMe: []SharedByMeRow{{
			BoardShareID: 22, BoardID: 7, BoardName: "Garden Shed",
			RecipientDisplayName: "Bob", ViewOnly: true, Since: "2026-06-01",
		}},
	}))

	for _, want := range []string{
		`id="shared-with-me"`, `id="shared-by-me"`,
		"Shared with me", "Shared by me",
		"Mint Hill", "Alice", "Garden Shed", "Bob",
		"View only", "2026-05-04", "2026-06-01",
		`href="/boards/5"`, `href="/boards/7"`,
		`action="/shares/11/remove"`, `action="/shares/22/withdraw"`,
		`hx-post="/shares/11/remove"`, `hx-target="#shared-with-me"`, `hx-swap="outerHTML"`,
		`hx-post="/shares/22/withdraw"`, `hx-target="#shared-by-me"`,
		"hx-confirm", "Remove", "Withdraw",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Sharing body missing %q", want)
		}
	}
}

// TestSharingSections_EmptyStatesInviteAction covers both empty lists.
func TestSharingSections_EmptyStatesInviteAction(t *testing.T) {
	withMe := renderPage(t, SharedWithMeSection(nil, ""))
	if !strings.Contains(withMe, "Nothing is shared with you") {
		t.Errorf("shared-with-me empty state missing, got %q", withMe)
	}
	byMe := renderPage(t, SharedByMeSection(nil, ""))
	if !strings.Contains(byMe, "You have not shared any boards") {
		t.Errorf("shared-by-me empty state missing, got %q", byMe)
	}
}

// TestSharingSections_RenderActionErrorInsideSection proves the in-place
// fragment shows an end-share refusal in an inline alert.
func TestSharingSections_RenderActionErrorInsideSection(t *testing.T) {
	withMe := renderPage(t, SharedWithMeSection(nil, "That share is no longer open."))
	if !strings.Contains(withMe, "alert-error") || !strings.Contains(withMe, "That share is no longer open.") {
		t.Errorf("shared-with-me action error missing, got %q", withMe)
	}
	byMe := renderPage(t, SharedByMeSection(nil, "Could not end the share. Try again."))
	if !strings.Contains(byMe, "alert-error") || !strings.Contains(byMe, "Could not end the share. Try again.") {
		t.Errorf("shared-by-me action error missing, got %q", byMe)
	}
}

// TestBoardSharePanel_StatesDisclosureAndForm covers the owner's Share panel:
// one email form posting to the board's share route, what a friend can and
// cannot see, and that it is view-only.
func TestBoardSharePanel_StatesDisclosureAndForm(t *testing.T) {
	body := renderPage(t, BoardSharePanel(BoardSharePanelData{BoardID: 7, BoardName: "Garden Shed"}))

	for _, want := range []string{
		`id="board-share-panel"`, "Garden Shed",
		`action="/boards/7/share"`, `hx-post="/boards/7/share"`,
		`hx-target="#board-share-panel"`, `hx-swap="outerHTML"`,
		`name="recipient_email"`, `type="email"`, `required`,
		"view-only", "They cannot change anything",
		"location", "configuration", "wiring", "firmware", "email",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("BoardSharePanel missing %q", want)
		}
	}
	if strings.Contains(body, "alert-error") || strings.Contains(body, "alert-success") {
		t.Errorf("panel without an outcome must show neither alert, got %q", body)
	}
}

// TestBoardSharePanel_RendersOutcomeAlerts covers the refusal and success
// alerts the panel renders after a share attempt.
func TestBoardSharePanel_RendersOutcomeAlerts(t *testing.T) {
	const refusal = "that email did not match one verified LeafLab account; check the email and have that person sign in on the web once"
	errBody := renderPage(t, BoardSharePanel(BoardSharePanelData{BoardID: 7, BoardName: "Garden Shed", Error: refusal}))
	if !strings.Contains(errBody, "alert-error") || !strings.Contains(errBody, refusal) {
		t.Errorf("refusal alert missing, got %q", errBody)
	}

	okBody := renderPage(t, BoardSharePanel(BoardSharePanelData{
		BoardID: 7, BoardName: "Garden Shed", Success: "Board shared view-only with friend@example.com.",
	}))
	if !strings.Contains(okBody, "alert-success") || !strings.Contains(okBody, "Board shared view-only with friend@example.com.") {
		t.Errorf("success alert missing, got %q", okBody)
	}
}

// TestBoardDetail_SharePanelOwnerOnly proves the Share panel and its form
// render only for the board's owner, on the Share tab.
func TestBoardDetail_SharePanelOwnerOnly(t *testing.T) {
	owned := renderPage(t, BoardDetail(layoutData(), BoardPageData{
		Tab:    TabShare,
		Detail: &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true},
	}))
	for _, want := range []string{`id="board-share-panel"`, `action="/boards/7/share"`, `href="/boards/7?tab=share"`} {
		if !strings.Contains(owned, want) {
			t.Errorf("owner board page missing %q", want)
		}
	}

	overview := renderPage(t, BoardDetail(layoutData(), BoardPageData{
		Tab:    TabOverview,
		Detail: &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true},
	}))
	if strings.Contains(overview, `id="board-share-panel"`) {
		t.Error("the Share panel belongs on the Share tab, not the overview")
	}

	other := renderPage(t, BoardDetail(layoutData(), BoardPageData{
		Tab:    TabShare,
		Detail: &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: false},
	}))
	for _, banned := range []string{`id="board-share-panel"`, "/boards/7/share"} {
		if strings.Contains(other, banned) {
			t.Errorf("non-owner board page must not contain %q", banned)
		}
	}
}

// TestBoardDetail_ShareOutcomeCarriedIntoPanel proves the board page passes
// the share outcome query fields into the owner's panel.
func TestBoardDetail_ShareOutcomeCarriedIntoPanel(t *testing.T) {
	const refusal = "that email did not match one verified LeafLab account; check the email and have that person sign in on the web once"
	errBody := renderPage(t, BoardDetail(layoutData(), BoardPageData{
		Tab:      TabShare,
		Detail:   &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true},
		ShareErr: refusal,
	}))
	if !strings.Contains(errBody, "alert-error") || !strings.Contains(errBody, refusal) {
		t.Errorf("board page missing share refusal, got %q", errBody)
	}

	okBody := renderPage(t, BoardDetail(layoutData(), BoardPageData{
		Tab:          TabShare,
		Detail:       &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true},
		ShareSuccess: "Board shared view-only with friend@example.com.",
	}))
	if !strings.Contains(okBody, "alert-success") || !strings.Contains(okBody, "Board shared view-only with friend@example.com.") {
		t.Errorf("board page missing share success, got %q", okBody)
	}
}
