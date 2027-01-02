package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/leaflab/ui/setuphelp"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// handleBoards is the boards list screen (#1502: FR4, FR5, NFR1). It calls
// ListBoardsWithState on leaflab-api with the signed-in user's own access
// token (NFR2 -- forwarded onto the request context by
// htmxauth.Authenticator.WithAccessToken in setupRoutes) and renders
// exactly what the API returns: every board (FR4), each board's
// API-supplied ReportingState verbatim (FR5), and nothing on a timer
// (NFR1). This handler runs no SQL and touches no board/sensor/
// sensor_reading table itself.
func (app *App) handleBoards(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	resp, err := app.api.ListBoardsWithState(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("ListBoardsWithState failed", "err", err)
	}

	layoutData := app.supportLayout(r.Context(), components.LayoutData{
		Title:         "Boards",
		User:          user,
		SetupHelp:     app.setupHelpOffered(),
		SupportNotice: app.supportNotice(r.Context()),
	})

	// resp.GetBoards() on a nil resp (the err != nil, non-Unauthenticated
	// path above) is safe: generated proto getters nil-check their
	// receiver and return the zero value.
	if renderErr := RenderTempl(w, r, "Boards", pages.Boards(layoutData, resp.GetBoards(), err)); renderErr != nil {
		app.log().Error("failed to render boards page", "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleBoardDetail is the board page, "/boards/{board_id}?tab=". An unknown
// or malformed board_id is a real 404, distinct from a board with no sensors.
func (app *App) handleBoardDetail(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	boardID, parseErr := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}

	q := r.URL.Query()
	// region_nudge, region_error and firmware_error are how the no-JS
	// redirects carry a write's outcome; each implies its tab.
	tab := pages.BoardTab(q.Get("tab"))
	if tab == "" {
		switch {
		case q.Get("region_nudge") != "" || q.Get("region_error") != "" || q.Get("release_error") != "" || q.Get("retire_error") != "":
			tab = pages.TabEdit
		case q.Get("firmware_error") != "":
			tab = pages.TabHistory
		case q.Get("share_error") != "" || q.Get("share_success") != "" ||
			q.Get("household_share_error") != "" || q.Get("household_share_success") != "":
			tab = pages.TabShare
		}
	}

	page, ok := app.loadBoardPage(w, r, boardID, tab)
	if !ok {
		return
	}
	if page.LoadErr == nil {
		// The FR11 review notice is rebuilt from the fresh detail: the write
		// response is gone by the time the redirected GET runs.
		if q.Get("region_nudge") == "1" {
			page.RegionNudge = boardRegionNudgeFromDetail(page.Detail)
		}
		page.RegionErr = q.Get("region_error")
		page.ReleaseErr = q.Get("release_error")
		page.RetireErr = q.Get("retire_error")
		if page.Detail.GetOwnedByCaller() {
			page.ActionErr = q.Get("firmware_error")
			page.ShareErr = q.Get("share_error")
			page.ShareSuccess = q.Get("share_success")
			page.HouseholdShareErr = q.Get("household_share_error")
			page.HouseholdShareSuccess = q.Get("household_share_success")
		}
	}
	if page.Detail.GetAccessLevel() != "view" {
		page.SetupHelpControl = app.boardOffersSetupHelpLink(r.Context(), user, page.Detail)
	}

	layoutData := app.supportLayout(r.Context(), components.LayoutData{Title: "Board Detail", User: user, SetupHelp: app.setupHelpOffered(), SupportNotice: app.supportNotice(r.Context())})
	if renderErr := RenderTempl(w, r, "Board Detail", pages.BoardDetail(layoutData, page)); renderErr != nil {
		app.log().Error("failed to render board detail page", "board_id", boardID, "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// boardOffersSetupHelpLink reports whether the board page links to setup
// help: an offline board while setup help is switched on and available.
func (app *App) boardOffersSetupHelpLink(ctx context.Context, info *htmxauth.UserInfo, d *leaflabapipb.GetBoardDetailResponse) bool {
	if d == nil || d.GetOnline() || !app.setupHelpOffered() || app.setupHelp == nil {
		return false
	}
	availability, err := app.setupHelp.Availability(ctx, app.setupHelpUser(ctx, info))
	if err != nil {
		return false
	}
	return availability.State == setuphelp.AvailabilityOn
}

// loadBoardPage fetches what one tab shows. The board comes first (it decides
// 404 and ownership); the rest run concurrently. It returns false after
// writing a response itself. A failed secondary call degrades only its section.
func (app *App) loadBoardPage(w http.ResponseWriter, r *http.Request, boardID int64, tab pages.BoardTab) (pages.BoardPageData, bool) {
	ctx := r.Context()
	page := pages.BoardPageData{Tab: tab, ShowAll: showAllSensors(r), HeartbeatMs: int(liveHeartbeat.Milliseconds())}
	if sv := supportViewFromContext(ctx); sv != nil {
		page.SupportPrefix = sv.Prefix
		page.SupportView = true
	}

	resp, err := app.api.GetBoardDetail(ctx, boardID)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return page, false
		}
		if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
			http.NotFound(w, r)
			return page, false
		}
		app.log().Warn("GetBoardDetail failed", "board_id", boardID, "err", err)
		page.LoadErr = err
		return page, true
	}
	page.Detail = resp
	owned := resp.GetOwnedByCaller()
	support := supportViewFromContext(ctx) != nil
	canChange := boardCanChange(resp)
	if resp.GetAccessLevel() == "view" {
		// View-only recipients (friends, location-only viewers and support
		// views) only get the overview: edit, history and sensor changes
		// render no controls for them and the API refuses writes too.
		page.Tab = pages.TabOverview
	} else {
		switch {
		case page.Tab == pages.TabEdit:
		case page.Tab == pages.TabHistory && canChange:
		case page.Tab == pages.TabSensorHistory && canChange:
		case page.Tab == pages.TabShare && owned:
		default:
			page.Tab = pages.TabOverview
		}
	}

	var wg sync.WaitGroup
	// Times show in the viewer's zone on every tab, including the change log.
	app.loadTimeZone(ctx, &wg, &page)
	if owned || support || canChange {
		wg.Go(func() {
			fw, err := app.api.GetBoardFirmwareStatus(ctx, boardID)
			if err != nil {
				app.log().Warn("GetBoardFirmwareStatus failed", "board_id", boardID, "err", err)
				return
			}
			page.Firmware = fw
		})
	}
	switch page.Tab {
	case pages.TabOverview:
		wg.Go(func() {
			page.Figures, page.FiguresErr = app.api.QueryReadings(ctx, buildSensorFiguresRequest(boardID, time.Now()))
			if page.FiguresErr != nil {
				app.log().Warn("QueryReadings (board 7-day figures) failed", "board_id", boardID, "err", page.FiguresErr)
			}
		})
	case pages.TabSensorHistory:
		app.loadSensorChanges(ctx, &wg, &page, boardID)
		wg.Go(func() {
			page.Wiring, page.WiringErr = app.loadWiringHistory(ctx, resp.GetSensors())
		})
	case pages.TabHistory:
		wg.Go(func() {
			page.History, page.HistoryErr = app.api.GetBoardFirmwareHistory(ctx, boardID)
			if page.HistoryErr != nil {
				app.log().Warn("GetBoardFirmwareHistory failed", "board_id", boardID, "err", page.HistoryErr)
			}
		})
	case pages.TabEdit:
		app.loadSensorChanges(ctx, &wg, &page, boardID)
		// Region pickers and chip forms render for the owner and for a
		// household member helping run the board (M17-07).
		if canChange {
			wg.Go(func() {
				page.AllRegions, page.PlacementAudience = app.boardPickerRegions(ctx, resp)
			})
			wg.Go(func() {
				page.ChipTypes, page.ChipTypesErr = app.listChipTypes(ctx)
			})
		}
	case pages.TabShare:
		if owned {
			wg.Go(func() {
				page.HouseholdName = app.ownerHouseholdLabel(ctx)
				if page.HouseholdName != "" {
					page.HouseholdShareID = app.openHouseholdShareID(ctx, "board", boardID)
				}
			})
		}
	}
	wg.Wait()
	return page, true
}

// boardCanChange reports whether the caller may change the board: its owner,
// or a household member who helps run it (M17-07). A view-only share, a
// location-only viewer and a support view get false.
func boardCanChange(resp *leaflabapipb.GetBoardDetailResponse) bool {
	return resp.GetOwnedByCaller() || resp.GetAccessLevel() == "change"
}

// boardPickerRegions fetches the region pickers' option source for one board's
// edit view, and for the owner the household audience each shared location
// reaches: the owner's own locations, or for a household member the owner's
// locations shared with the household (FR 877beeab).
func (app *App) boardPickerRegions(ctx context.Context, resp *leaflabapipb.GetBoardDetailResponse) ([]*leaflabapipb.RegionTreeNode, pages.SharedPlacement) {
	if resp.GetOwnedByCaller() {
		forest, err := app.api.GetRegionTree(ctx, 0)
		if err != nil {
			app.log().Warn("GetRegionTree (forest for pickers) failed", "board_id", resp.GetBoardId(), "err", err)
		}
		nodes := forest.GetRegions()
		return pages.FlattenRegions(nodes), app.loadPlacementAudience(ctx, nodes)
	}
	if resp.GetAccessLevel() != "change" {
		return nil, pages.SharedPlacement{}
	}
	forest, err := app.api.GetRegionTree(ctx, 0, true)
	if err != nil {
		app.log().Warn("GetRegionTree including shared (forest for pickers) failed", "board_id", resp.GetBoardId(), "err", err)
	}
	var out []*leaflabapipb.RegionTreeNode
	for _, n := range pages.FlattenRegions(forest.GetRegions()) {
		if n.GetAccessLevel() == "view" {
			out = append(out, n)
		}
	}
	return out, pages.SharedPlacement{}
}

// loadPlacementAudience names the household members who will see a sensor the
// owner places in (or beneath) a location shared with their household, and
// which of the owner's own locations are shared (FR bd7e67d4). Empty when the
// owner shares no location with their household.
func (app *App) loadPlacementAudience(ctx context.Context, ownedForest []*leaflabapipb.RegionTreeNode) pages.SharedPlacement {
	var shared pages.SharedPlacement
	shares, err := app.api.ListShares(ctx)
	if err != nil {
		app.log().Warn("ListShares failed while naming placement audience", "err", err)
		return shared
	}
	sharedRoots := make(map[int64]bool)
	for _, row := range shares.GetSharedByMe() {
		if row.GetShareKind() != leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD {
			continue
		}
		if row.GetTargetKind() != leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION {
			continue
		}
		if id := shareTargetID(row.GetTargetId(), 0); id > 0 {
			sharedRoots[id] = true
		}
	}
	if len(sharedRoots) == 0 {
		return shared
	}
	household, err := app.api.GetHousehold(ctx)
	if err != nil {
		app.log().Warn("GetHousehold failed while naming placement audience", "err", err)
		return shared
	}
	shared.Regions = make(map[int64]bool)
	var mark func(nodes []*leaflabapipb.RegionTreeNode, inShared bool)
	mark = func(nodes []*leaflabapipb.RegionTreeNode, inShared bool) {
		for _, n := range nodes {
			inside := inShared || sharedRoots[n.GetRegionId()]
			if inside {
				shared.Regions[n.GetRegionId()] = true
			}
			mark(n.GetChildren(), inside)
		}
	}
	mark(ownedForest, false)
	for _, m := range household.GetMembers() {
		if name := strings.TrimSpace(m.GetDisplayName()); name != "" {
			shared.Members = append(shared.Members, name)
		}
	}
	return shared
}

// showAllSensors reports whether the overview was asked for hidden sensors. A
// form post carries the choice only in the address htmx says it came from.
func showAllSensors(r *http.Request) bool {
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		current, err := url.Parse(r.Header.Get("HX-Current-URL"))
		if err != nil {
			return false
		}
		q = current.Query()
	}
	return q.Get("sensors") == "all"
}

// loadTimeZone fetches the zone a view's times show in.
func (app *App) loadTimeZone(ctx context.Context, wg *sync.WaitGroup, page *pages.BoardPageData) {
	wg.Go(func() {
		page.TimeZone, page.TimeLocation = app.userTimeZone(ctx)
	})
}

// loadSensorChanges fetches the change list and the zone its times show in.
func (app *App) loadSensorChanges(ctx context.Context, wg *sync.WaitGroup, page *pages.BoardPageData, boardID int64) {
	app.loadTimeZone(ctx, wg, page)
	wg.Go(func() {
		changes, err := app.api.ListSensorChanges(ctx, boardID)
		if err != nil {
			app.log().Warn("ListSensorChanges failed", "board_id", boardID, "err", err)
			page.ChangesErr = err
			return
		}
		page.Changes = changes.GetChanges()
	})
}

// handleRenameBoard is FR3's write path, routed at
// "POST /boards/{board_id}/rename" (main.go's setupRoutes). It calls
// RenameBoard on leaflab-api with the signed-in user's own access token
// (NFR2) and re-renders exactly the "#board-header" fragment
// (pages.BoardHeader) via HTMX, matching the renameBoardForm's
// hx-target="#board-header" hx-swap="outerHTML" -- never the full page,
// and never a 500 for the two expected rejection cases:
//
//   - codes.InvalidArgument (empty/whitespace-only name) and
//     codes.PermissionDenied (non-owner or unowned board, FR5 has no admin
//     exception) both render as an inline message inside the fragment, not
//     an error page or a hard failure.
//   - Any other failure (transport/Internal) logs a warning and still
//     re-renders the fragment with a generic inline message -- the rename
//     attempt failed, but the page must not break.
//
// After either outcome, the board's current state is re-fetched via
// GetBoardDetail (not assumed from the request) so the fragment always
// reflects what leaflab-api actually has -- including on a rejected
// rename, where the form must re-show the unchanged current name, not
// whatever the caller typed.
func (app *App) handleRenameBoard(w http.ResponseWriter, r *http.Request) {
	boardID, parseErr := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	name := r.FormValue("name")

	var renameErr string
	if _, err := app.api.RenameBoard(r.Context(), boardID, name); err != nil {
		if st, ok := status.FromError(err); ok {
			switch st.Code() {
			case codes.Unauthenticated:
				// Same re-authenticate flow as handleBoardDetail's
				// identical branch -- see its comment for why this is a
				// redirect, not an error page.
				loginURL := "/auth/login?next=" + url.QueryEscape(fmt.Sprintf("/boards/%d", boardID))
				if r.Header.Get("HX-Request") == "true" {
					w.Header().Set("HX-Redirect", loginURL)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				http.Redirect(w, r, loginURL, http.StatusSeeOther)
				return
			case codes.InvalidArgument, codes.PermissionDenied:
				renameErr = st.Message()
			default:
				app.log().Warn("RenameBoard failed", "board_id", boardID, "err", err)
				renameErr = "Failed to rename board."
			}
		} else {
			app.log().Warn("RenameBoard failed", "board_id", boardID, "err", err)
			renameErr = "Failed to rename board."
		}
	}

	resp, err := app.api.GetBoardDetail(r.Context(), boardID)
	if err != nil {
		if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetBoardDetail failed after rename attempt", "board_id", boardID, "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	if renderErr := pages.BoardHeader(boardID, resp.GetDeviceId(), resp.GetBoardName(), boardCanChange(resp), true, renameErr).Render(r.Context(), w); renderErr != nil {
		app.log().Error("failed to render board header fragment", "board_id", boardID, "err", renderErr)
	}
}

// handleReleaseBoard releases the caller's board. It is a plain form post:
// success leaves the board page for the list, a refusal returns to the edit tab.
func (app *App) handleReleaseBoard(w http.ResponseWriter, r *http.Request) {
	boardID, err := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	back := fmt.Sprintf("/boards/%d?tab=edit&release_error=", boardID)
	if r.FormValue("confirm") != "1" {
		http.Redirect(w, r, back+url.QueryEscape("Tick the box to confirm the release."), http.StatusSeeOther)
		return
	}
	if err := app.api.ReleaseBoard(r.Context(), boardID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("release board refused or failed", "board_id", boardID, "err", err)
		msg := "Could not release the board. Try again."
		if refusal, ok := ownerOnlyRefusalMessage(err); ok {
			msg = refusal
		} else if status.Code(err) == codes.PermissionDenied {
			msg = "You do not own this board."
		}
		http.Redirect(w, r, back+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/boards", http.StatusSeeOther)
}

// -- #2318: placement UI (FR7 sensor place/move, FR10/FR11 board recorded
// region) ---------------------------------------------------------------

// handlePlaceSensor is FR7's place/move form's POST target (#2318), routed
// at "POST /sensors/{sensor_id}/place". It calls PlaceSensor on leaflab-api
// with the signed-in user's own access token (NFR2, forwarded by
// htmxauth.Authenticator.WithAccessToken in setupRoutes) and re-renders only
// the affected sensor row -- never the whole page -- so the place/move
// control's hx-target="#sensor-row-N"/hx-swap="outerHTML" can swap it in
// place, the exact flow handleRenameSensor established for this row.
//
// One control serves assign and move: PlaceSensor is the API's only
// placement write, and the write is an ordinary Postgres write (LB2) --
// immediate effect, no device round trip expected or waited on. The re-render
// fetches GetBoardDetail fresh, so the row always shows what leaflab-api
// actually has, never an assumed success.
//
// Rejections render an inline message on the row -- never a 500 and never a
// silent no-op: codes.InvalidArgument (region_id <= 0),
// codes.NotFound (unknown sensor or region), codes.PermissionDenied
// (non-owner or unowned board, NFR2). A tampered form (non-numeric or
// non-positive region_id) is refused client-side with a 400 before the RPC
// -- the same tampered-form treatment parseOptionalRegionID's callers use.
func (app *App) handlePlaceSensor(w http.ResponseWriter, r *http.Request) {
	sensorID, parseErr := strconv.ParseInt(r.PathValue("sensor_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	// board_id rides along as a hidden field (board_detail.templ's
	// placeSensorForm) -- the RPC itself only needs sensor_id and region_id,
	// but this handler needs board_id to re-fetch and re-render the row
	// afterward; there is no RPC that maps sensor_id back to board_id on
	// this side (see #1504's sensor_history.templ doc comment for the same
	// existing gap). The row's other context (device id, reading, state)
	// comes from the fresh GetBoardDetail, not this form.
	boardID, boardIDErr := strconv.ParseInt(r.FormValue("board_id"), 10, 64)
	if boardIDErr != nil {
		http.NotFound(w, r)
		return
	}

	// region_id is required and must be a real region id (> 0): PlaceSensor
	// has no unassign case (api.proto), so an empty/zero/non-numeric value
	// is a tampered form, not an API round trip.
	regionID, regionIDErr := strconv.ParseInt(r.FormValue("region_id"), 10, 64)
	if regionIDErr != nil || regionID <= 0 {
		http.Error(w, "invalid region_id", http.StatusBadRequest)
		return
	}

	var placementErrMsg string
	if _, err := app.api.PlaceSensor(r.Context(), sensorID, regionID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("place sensor refused or failed", "sensor_id", sensorID, "board_id", boardID, "region_id", regionID, "err", err)
		placementErrMsg = placeSensorErrorMessage(err)
	} else {
		app.log().Info("sensor placed", "sensor_id", sensorID, "board_id", boardID, "region_id", regionID)
	}

	app.renderSensorRow(w, r, boardID, sensorID, "", placementErrMsg, nil)
}

// handleSetBoardRegion is FR10's set/change/clear form's POST target
// (#2318), routed at "POST /boards/{board_id}/region". It calls
// SetBoardRegion on leaflab-api with the signed-in user's own access token
// (NFR2; the owner-only check is the RPC's authorizeBoardWrite) and
// re-renders exactly the
// "#board-region-card" fragment (pages.BoardRegionCard) via HTMX -- the
// picker's hx-target="#board-region-card" hx-swap="outerHTML" -- never the
// whole page.
//
// The response's FR11 nudge snapshot (the board's sensors with their
// current placements, read post-write) is what the re-rendered card's
// non-blocking notice lists -- verbatim from the response, never rebuilt
// from a later read -- and the card's recorded-region display comes from
// the response's post-write fields; a fresh GetBoardDetail supplies only
// the ownership flag and, with a GetRegionTree forest, the pickers'
// options. No handler here ever calls PlaceSensor: FR10 bookkeeping never
// moves a sensor (FR11's nudge is display-only).
//
// A rejection (codes.NotFound unknown board/region, codes.PermissionDenied
// non-owner/unowned, codes.FailedPrecondition no-op refusals like
// recording the already-recorded region or clearing an unrecorded board)
// re-renders the fragment with the API's message inline -- never a 500,
// and never a silent no-op. For non-HTMX requests (no-JS fallback), the
// outcome rides the redirect instead: success lands on
// "/boards/{id}?tab=edit&region_nudge=1" (the notice rebuilt from a fresh
// GetBoardDetail), a failure on "/boards/{id}?tab=edit&region_error=..." -- the
// same query-param-carried mechanism handleClaimBoard's claim_error uses.
func (app *App) handleSetBoardRegion(w http.ResponseWriter, r *http.Request) {
	boardID, parseErr := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	// Two forms post to this route: the picker form (a required region_id)
	// and the clear form (clear=1, no region_id -- a board's un-recorded
	// state is the absence of an open board_region_history row; there is no
	// region_id = 0 sentinel to send). A non-numeric or non-positive
	// region_id is a tampered form, refused with a 400 before the RPC --
	// the same treatment parseOptionalRegionID's callers give a tampered
	// parent picker.
	var regionID *int64
	if r.FormValue("clear") != "1" {
		parsed, regionIDErr := strconv.ParseInt(r.FormValue("region_id"), 10, 64)
		if regionIDErr != nil || parsed <= 0 {
			http.Error(w, "invalid region_id", http.StatusBadRequest)
			return
		}
		regionID = &parsed
	}

	setResp, err := app.api.SetBoardRegion(r.Context(), boardID, regionID)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("set board region refused or failed", "board_id", boardID, "clear", regionID == nil, "err", err)

		if r.Header.Get("HX-Request") == "true" {
			app.renderBoardRegionCard(w, r, boardID, nil, nil, boardRegionErrorMessage(err))
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/boards/%d?tab=edit&region_error=%s", boardID, url.QueryEscape(boardRegionErrorMessage(err))), http.StatusSeeOther)
		return
	}

	app.log().Info("board recorded region changed",
		"board_id", boardID,
		"recorded_region_id", setResp.GetRegionId(),
		"sensors_in_nudge", len(setResp.GetSensors()))

	if r.Header.Get("HX-Request") == "true" {
		// The nudge lists the board's sensors with their current placements
		// verbatim from this write's response (FR11's stated input) -- not
		// re-read from a later GetBoardDetail, which could already differ.
		nudge := &pages.BoardRegionNudge{
			NewRegionName: setResp.GetRegionName(),
			Cleared:       setResp.RegionId == nil,
			Sensors:       setResp.GetSensors(),
		}
		app.renderBoardRegionCard(w, r, boardID, setResp, nudge, "")
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/boards/%d?tab=edit&region_nudge=1", boardID), http.StatusSeeOther)
}

// renderBoardRegionCard re-renders the board detail screen's
// "#board-region-card" fragment (pages.BoardRegionCard) after a
// set/change/clear attempt -- success or failure. Every outcome responds
// from freshly observed state: a fresh GetBoardDetail supplies the
// ownership signal the owner-gated controls render from (and the recorded
// region itself on a failure, where the write was refused), while the
// successful write's own response supplies the post-write recorded region
// and the FR11 nudge snapshot. A GetRegionTree forest fetch (best-effort)
// supplies the pickers' options. Never called for a non-HTMX request --
// the callers redirect instead -- and never a 500 for an expected
// rejection: only a failed post-attempt reload 500s, matching
// renderSensorRow's precedent.
func (app *App) renderBoardRegionCard(w http.ResponseWriter, r *http.Request, boardID int64, setResp *leaflabapipb.SetBoardRegionResponse, nudge *pages.BoardRegionNudge, actionErr string) {
	detail, err := app.api.GetBoardDetail(r.Context(), boardID)
	if err != nil {
		app.log().Warn("GetBoardDetail failed while rendering board region card", "board_id", boardID, "err", err)
		http.Error(w, "Failed to reload board", http.StatusInternalServerError)
		return
	}

	var (
		allRegions []*leaflabapipb.RegionTreeNode
		audience   pages.SharedPlacement
	)
	if boardCanChange(detail) {
		allRegions, audience = app.boardPickerRegions(r.Context(), detail)
	}

	// Post-write recorded region from the write response when the write
	// succeeded; the freshly re-read board state otherwise (a rejected
	// write must re-show the unchanged recorded region, not whatever the
	// caller attempted).
	recordedRegionID := detail.RecordedRegionId
	recordedRegionName := detail.GetRecordedRegionName()
	if setResp != nil {
		recordedRegionID = setResp.RegionId
		recordedRegionName = setResp.GetRegionName()
	}

	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	if renderErr := pages.BoardRegionCard(boardID, boardCanChange(detail), detail.GetPlacedSomewhereNotShared(), recordedRegionID, recordedRegionName, allRegions, audience, nudge, actionErr).Render(r.Context(), w); renderErr != nil {
		app.log().Error("failed to render board region card", "board_id", boardID, "err", renderErr)
	}
}

// boardRegionNudgeFromDetail builds the FR11 review notice from a freshly
// read GetBoardDetail -- the no-JS redirect path, where the
// SetBoardRegionResponse that carried the post-write snapshot no longer
// exists by the time the redirected GET runs. The sensors' placements come
// from the detail response's (equally current) region fields; the notice
// text reflects what the recorded region is now, read from the same
// response.
func boardRegionNudgeFromDetail(resp *leaflabapipb.GetBoardDetailResponse) *pages.BoardRegionNudge {
	sensors := make([]*leaflabapipb.BoardSensorRegion, 0, len(resp.GetSensors()))
	for _, s := range resp.GetSensors() {
		sensors = append(sensors, &leaflabapipb.BoardSensorRegion{
			SensorId:   s.GetSensorId(),
			SensorName: s.GetSensorName(),
			RegionId:   s.RegionId,
			RegionName: s.GetRegionName(),
		})
	}
	return &pages.BoardRegionNudge{
		NewRegionName: resp.GetRecordedRegionName(),
		Cleared:       resp.RecordedRegionId == nil,
		Sensors:       sensors,
	}
}

// placeSensorErrorMessage turns a PlaceSensor error into the message the
// sensor row's Region cell shows inline. codes.PermissionDenied gets a
// purpose-built message -- the raw status can name the caller's OIDC
// subject ("no leaflab_user found for subject ..."), nothing the page's
// reader can act on (the same reasoning as handlers_regions.go's
// regionWriteErrorMessage); every other expected status
// (InvalidArgument/NotFound) surfaces the API's own display-ready message
// verbatim, and anything else (transport/Internal) falls back to the raw
// error text rather than hiding it.
//
// The status is extracted with a direct errors.As against the GRPCStatus()
// *status.Status interface -- NOT status.FromError/Convert:
// LeafLabClient wraps every RPC error with %w, and grpc >=1.60's FromError
// answers a wrapped status with a clone whose message it rewrites to the
// full err.Error() text ("failed to ... sensor N: rpc error: ..."), so the
// API's own message would never surface. errors.As on the same interface
// grpc's FromError uses internally hands back the original, unrewritten
// status instead.
func placeSensorErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &gs) {
		return "Failed to place sensor: " + err.Error()
	}
	st := gs.GRPCStatus()
	if st == nil {
		return "Failed to place sensor: " + err.Error()
	}
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		return refusal
	}
	switch st.Code() {
	case codes.PermissionDenied:
		return "You do not own this board."
	default:
		return st.Message()
	}
}

// boardRegionErrorMessage turns a SetBoardRegion error into the message the
// board region card shows inline -- the same mapping shape and
// errors.As GRPCStatus() extraction placeSensorErrorMessage uses (see its
// doc comment for why FromError/Convert is avoided). codes.PermissionDenied
// gets a purpose-built message (the raw status can name the caller's OIDC
// subject); the no-op refusals (FailedPrecondition: "board %d is already
// recorded in region %d", "board %d has no recorded region") and the
// NotFound cases surface the API's own messages verbatim -- they are
// display-ready and say exactly what the user needs to change.
func boardRegionErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &gs) {
		return "Failed to record board region: " + err.Error()
	}
	st := gs.GRPCStatus()
	if st == nil {
		return "Failed to record board region: " + err.Error()
	}
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		return refusal
	}
	switch st.Code() {
	case codes.PermissionDenied:
		return "You do not own this board."
	default:
		return st.Message()
	}
}
