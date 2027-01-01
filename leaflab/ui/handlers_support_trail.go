package main

import (
	"context"
	"net/http"
	"time"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// supportNotice loads the new-visit notice for the shared layout. A failure
// returns nil so a notice never breaks another page.
func (app *App) supportNotice(ctx context.Context) *components.SupportNotice {
	if app == nil || app.api == nil {
		return nil
	}
	resp, err := app.api.GetSupportNotice(ctx)
	if err != nil {
		if !isUnauthenticatedErr(err) {
			app.log().Warn("GetSupportNotice failed", "err", err)
		}
		return nil
	}
	if !resp.GetHasNotice() {
		return nil
	}

	now := time.Now()
	notice := &components.SupportNotice{}
	for _, entry := range resp.GetEntries() {
		sa := entry.GetSupportAccess()
		if sa == nil {
			continue
		}
		if sa.GetEndedAt() == nil && sa.GetExpiresAt() != nil && sa.GetExpiresAt().AsTime().After(now) {
			notice.Active = true
			_, loc := app.userTimeZone(ctx)
			notice.EndsAt = sa.GetExpiresAt().AsTime().In(loc).Format("Mon 2 Jan 15:04 MST")
			break
		}
	}
	return notice
}

// handleSupportTrail serves "GET /support-trail": the signed-in owner's own
// list of support accesses, newest first, with what was viewed under each.
func (app *App) handleSupportTrail(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	_, loc := app.userTimeZone(r.Context())

	resp, err := app.api.ListSupportTrail(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("ListSupportTrail failed", "err", err)
	}

	// Opening the list clears the new-visit notice. Best-effort: a failure
	// here never breaks the list itself.
	if err == nil {
		if _, markErr := app.api.MarkSupportTrailOpened(r.Context()); markErr != nil {
			app.log().Warn("MarkSupportTrailOpened failed", "err", markErr)
		}
	}

	layoutData := components.LayoutData{
		Title:     "Support trail",
		User:      user,
		SetupHelp: app.setupHelpOffered(),
	}
	if renderErr := RenderTempl(w, r, "Support trail", pages.SupportTrail(
		layoutData,
		buildSupportTrailItems(resp.GetEntries(), loc, time.Now()),
		err,
	)); renderErr != nil {
		app.log().Error("failed to render support trail page", "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// buildSupportTrailItems turns the trail into the page's display rows, with
// each time shown in the owner's own time zone.
func buildSupportTrailItems(entries []*leaflabapipb.SupportTrailEntry, loc *time.Location, now time.Time) []pages.SupportTrailItem {
	if loc == nil {
		loc = time.UTC
	}
	items := make([]pages.SupportTrailItem, 0, len(entries))
	for _, entry := range entries {
		sa := entry.GetSupportAccess()
		if sa == nil {
			continue
		}
		adminName := sa.GetAdminDisplayName()
		if adminName == "" {
			adminName = "An admin"
		}
		item := pages.SupportTrailItem{
			AdminName: adminName,
			Reason:    sa.GetReason(),
			Started:   formatSupportTime(sa.GetStartedAt(), loc),
			Ended:     supportAccessEndLabel(sa, loc, now),
		}
		item.Groups = groupSupportViews(entry.GetViews())
		items = append(items, item)
	}
	return items
}

func formatSupportTime(ts *timestamppb.Timestamp, loc *time.Location) string {
	if ts == nil {
		return ""
	}
	return ts.AsTime().In(loc).Format("Mon 2 Jan 2006 15:04 MST")
}

func supportAccessEndLabel(sa *leaflabapipb.SupportAccess, loc *time.Location, now time.Time) string {
	switch {
	case sa.GetEndedAt() != nil:
		return "Ended " + sa.GetEndedAt().AsTime().In(loc).Format("Mon 2 Jan 2006 15:04 MST")
	case sa.GetExpiresAt() == nil:
		return ""
	case sa.GetExpiresAt().AsTime().After(now):
		return "Ends " + sa.GetExpiresAt().AsTime().In(loc).Format("Mon 2 Jan 2006 15:04 MST")
	default:
		return "Ended " + sa.GetExpiresAt().AsTime().In(loc).Format("Mon 2 Jan 2006 15:04 MST")
	}
}

// groupSupportViews lists the viewed items under one access by kind, keeping
// each name as it was when viewed.
func groupSupportViews(views []*leaflabapipb.SupportAccessView) []pages.SupportTrailGroup {
	kinds := []struct {
		kind  leaflabapipb.SupportViewKind
		label string
	}{
		{leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_BOARD, "Boards"},
		{leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_SENSOR, "Sensors"},
		{leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_LOCATION, "Locations"},
	}
	groups := make([]pages.SupportTrailGroup, 0, len(kinds))
	for _, k := range kinds {
		names := make([]string, 0)
		for _, v := range views {
			if v.GetViewKind() != k.kind {
				continue
			}
			name := v.GetName()
			if name == "" {
				name = "Unnamed"
			}
			names = append(names, name)
		}
		if len(names) > 0 {
			groups = append(groups, pages.SupportTrailGroup{Label: k.label, Names: names})
		}
	}
	return groups
}
