package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// handlers_sharing.go owns the web UI's sharing surfaces: the
// both-directions sharing page at GET /sharing, the POST targets that share an
// owned board view-only with one person (POST /boards/{board_id}/share),
// withdraw a share the caller granted (POST /shares/{share_id}/withdraw) and
// remove a share the caller received (POST /shares/{share_id}/remove), plus
// the household share targets added for M17-08: share an owned board or
// location with the caller's household (POST /boards/{board_id}/share/household
// and POST /regions/{region_id}/share/household) and withdraw one household
// share (POST /household-shares/{share_id}/withdraw). Every write path uses
// the web-sign-in-only share RPCs (ShareBoard, EndBoardShare and M17-04's
// ShareWithHousehold, EndHouseholdShare), which the API refuses to
// credentials; this UI runs no ownership filtering of its own.

// handleSharing serves GET /sharing, listing shares granted to and by the
// signed-in user from ListShares.
func (app *App) handleSharing(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	layoutData := components.LayoutData{
		Title:         "Sharing",
		User:          user,
		SetupHelp:     app.setupHelpOffered(),
		SupportNotice: app.supportNotice(r.Context()),
	}

	data := pages.SharingData{ActionErr: r.URL.Query().Get("error")}
	resp, err := app.api.ListShares(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("ListShares failed", "err", err)
		data.LoadErr = err
	} else {
		data.SharedWithMe, data.SharedByMe, data.HouseholdWithMe, data.HouseholdByMe = sharingRows(resp)
	}

	if renderErr := RenderTempl(w, r, "Sharing", pages.Sharing(layoutData, data)); renderErr != nil {
		app.log().Error("failed to render sharing page", "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleShareBoard serves POST /boards/{board_id}/share, the owner's Share
// action on one board page.
func (app *App) handleShareBoard(w http.ResponseWriter, r *http.Request) {
	boardID, err := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	email := strings.TrimSpace(r.FormValue("recipient_email"))

	var shareErr, success string
	if _, err := app.api.ShareBoard(r.Context(), boardID, email); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("board share refused or failed", "board_id", boardID, "err", err)
		shareErr = shareBoardErrorMessage(err)
	} else {
		success = "Board shared view-only with " + email + "."
		app.log().Info("board shared", "board_id", boardID)
	}

	if r.Header.Get("HX-Request") != "true" {
		target := fmt.Sprintf("/boards/%d?tab=%s", boardID, pages.TabShare)
		if shareErr != "" {
			target += "&share_error=" + url.QueryEscape(shareErr)
		} else {
			target += "&share_success=" + url.QueryEscape(success)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	detail, err := app.api.GetBoardDetail(r.Context(), boardID)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		if status.Code(err) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetBoardDetail failed after share attempt", "board_id", boardID, "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	panel := app.boardSharePanel(r.Context(), boardID, detail, shareErr, success, "", "")
	if renderErr := panel.Render(r.Context(), w); renderErr != nil {
		app.log().Error("failed to render board share panel", "board_id", boardID, "err", renderErr)
	}
}

// handleWithdrawShare serves POST /shares/{share_id}/withdraw, the owner
// ending one share they granted.
func (app *App) handleWithdrawShare(w http.ResponseWriter, r *http.Request) {
	shareID, err := strconv.ParseInt(r.PathValue("share_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var actionErr string
	if _, err := app.api.EndBoardShare(r.Context(), shareID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("withdraw board share refused or failed", "board_share_id", shareID, "err", err)
		actionErr = endBoardShareErrorMessage(err)
	} else {
		app.log().Info("board share withdrawn", "board_share_id", shareID)
	}
	app.renderSharingSectionAfterAction(w, r, sharingSectionByMe, actionErr)
}

// handleRemoveShare serves POST /shares/{share_id}/remove, the recipient
// ending one share granted to them.
func (app *App) handleRemoveShare(w http.ResponseWriter, r *http.Request) {
	shareID, err := strconv.ParseInt(r.PathValue("share_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var actionErr string
	if _, err := app.api.EndBoardShare(r.Context(), shareID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("remove board share refused or failed", "board_share_id", shareID, "err", err)
		actionErr = endBoardShareErrorMessage(err)
	} else {
		app.log().Info("board share removed by recipient", "board_share_id", shareID)
	}
	app.renderSharingSectionAfterAction(w, r, sharingSectionWithMe, actionErr)
}

// sharingSection names one of the /sharing page's lists, which one in-place
// action re-renders.
type sharingSection int

const (
	sharingSectionWithMe sharingSection = iota
	sharingSectionByMe
	sharingSectionHouseholdByMe
)

// renderSharingSectionAfterAction re-renders one sharing list from fresh
// ListShares state after an end-share action, or redirects back to /sharing
// for a no-JS form post.
func (app *App) renderSharingSectionAfterAction(w http.ResponseWriter, r *http.Request, section sharingSection, actionErr string) {
	if r.Header.Get("HX-Request") != "true" {
		target := "/sharing"
		if actionErr != "" {
			target += "?error=" + url.QueryEscape(actionErr)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	var (
		sharedWithMe  []pages.SharedWithMeRow
		sharedByMe    []pages.SharedByMeRow
		householdByMe []pages.HouseholdSharedByMeRow
	)
	if resp, err := app.api.ListShares(r.Context()); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("ListShares failed after share action", "err", err)
		actionErr = "Could not refresh your shares. Reload the page."
	} else {
		sharedWithMe, sharedByMe, _, householdByMe = sharingRows(resp)
	}

	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	var renderErr error
	switch section {
	case sharingSectionWithMe:
		renderErr = pages.SharedWithMeSection(sharedWithMe, actionErr).Render(r.Context(), w)
	case sharingSectionByMe:
		renderErr = pages.SharedByMeSection(sharedByMe, actionErr).Render(r.Context(), w)
	default:
		renderErr = pages.HouseholdSharedByMeSection(householdByMe, actionErr).Render(r.Context(), w)
	}
	if renderErr != nil {
		app.log().Error("failed to render sharing section", "err", renderErr)
	}
}

// sharingRows projects the ListShares response onto the sharing page's rows:
// friend board shares in both directions, and household board and location
// shares in both directions (M17-04/M17-05), split by the row's share kind.
func sharingRows(resp *leaflabapipb.ListSharesResponse) (withMe []pages.SharedWithMeRow, byMe []pages.SharedByMeRow, householdWithMe []pages.HouseholdSharedWithMeRow, householdByMe []pages.HouseholdSharedByMeRow) {
	for _, s := range resp.GetSharedWithMe() {
		if s.GetShareKind() == leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD {
			householdWithMe = append(householdWithMe, pages.HouseholdSharedWithMeRow{
				HouseholdShareID: s.GetHouseholdShareId(),
				TargetKind:       shareTargetKindLabel(s.GetTargetKind()),
				TargetID:         shareTargetID(s.GetTargetId(), s.GetBoardId()),
				TargetName:       shareTargetLabel(s.GetTargetName(), s.GetBoardName(), s.GetTargetId()),
				OwnerDisplayName: s.GetOwnerDisplayName(),
				HelpRun:          shareGrantsHelpRun(s.GetAccess()),
				Since:            formatShareSince(s.GetSince()),
			})
			continue
		}
		withMe = append(withMe, pages.SharedWithMeRow{
			BoardShareID:     s.GetBoardShareId(),
			BoardID:          s.GetBoardId(),
			BoardName:        shareBoardLabel(s.GetBoardName(), s.GetBoardId()),
			OwnerDisplayName: s.GetOwnerDisplayName(),
			ViewOnly:         s.GetViewOnly(),
			Since:            formatShareSince(s.GetSince()),
		})
	}
	for _, s := range resp.GetSharedByMe() {
		if s.GetShareKind() == leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD {
			householdByMe = append(householdByMe, pages.HouseholdSharedByMeRow{
				HouseholdShareID: s.GetHouseholdShareId(),
				TargetKind:       shareTargetKindLabel(s.GetTargetKind()),
				TargetID:         shareTargetID(s.GetTargetId(), s.GetBoardId()),
				TargetName:       shareTargetLabel(s.GetTargetName(), s.GetBoardName(), s.GetTargetId()),
				HouseholdName:    s.GetSharedWithDisplayName(),
				HelpRun:          shareGrantsHelpRun(s.GetAccess()),
				Since:            formatShareSince(s.GetSince()),
			})
			continue
		}
		byMe = append(byMe, pages.SharedByMeRow{
			BoardShareID:         s.GetBoardShareId(),
			BoardID:              s.GetBoardId(),
			BoardName:            shareBoardLabel(s.GetBoardName(), s.GetBoardId()),
			RecipientDisplayName: s.GetRecipientDisplayName(),
			ViewOnly:             s.GetViewOnly(),
			Since:                formatShareSince(s.GetSince()),
		})
	}
	return withMe, byMe, householdWithMe, householdByMe
}

// shareTargetKindLabel words what a household share grants, matching the
// share page's link helper.
func shareTargetKindLabel(kind leaflabapipb.ShareTargetKind) string {
	if kind == leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION {
		return "location"
	}
	return "board"
}

// shareTargetID is the shared item's id, falling back to the board id for a
// row that predates target_id.
func shareTargetID(targetID, boardID int64) int64 {
	if targetID > 0 {
		return targetID
	}
	return boardID
}

// shareTargetLabel is the shared item's name, falling back to its board name
// and then a plain id label.
func shareTargetLabel(targetName, boardName string, targetID int64) string {
	if name := strings.TrimSpace(targetName); name != "" {
		return name
	}
	if name := strings.TrimSpace(boardName); name != "" {
		return name
	}
	return fmt.Sprintf("Item %d", targetID)
}

// shareGrantsHelpRun reports whether a household share lets members help run
// the shared board (M17-07) rather than only view it.
func shareGrantsHelpRun(access leaflabapipb.SharedAccess) bool {
	return access == leaflabapipb.SharedAccess_SHARED_ACCESS_HELP_RUN
}

func shareBoardLabel(boardName string, boardID int64) string {
	if boardName != "" {
		return boardName
	}
	return fmt.Sprintf("Board %d", boardID)
}

func sharePanelBoardName(detail *leaflabapipb.GetBoardDetailResponse) string {
	if detail.GetBoardName() != "" {
		return detail.GetBoardName()
	}
	return detail.GetDeviceId()
}

func formatShareSince(ts *timestamppb.Timestamp) string {
	if ts == nil {
		return ""
	}
	return ts.AsTime().UTC().Format("2006-01-02")
}

// shareBoardErrorMessage turns a ShareBoard error into the inline message the
// Share panel shows. InvalidArgument carries the API's single refusal message
// (bad email, no account, several accounts or an unverified email).
func shareBoardErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &gs) || gs.GRPCStatus() == nil {
		return "Could not share this board. Try again."
	}
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		return refusal
	}
	st := gs.GRPCStatus()
	switch st.Code() {
	case codes.InvalidArgument:
		return st.Message()
	case codes.PermissionDenied:
		return "Only the board's owner can share it."
	case codes.AlreadyExists:
		return "This board is already shared with that account."
	default:
		return "Could not share this board. Try again."
	}
}

// ownerHouseholdLabel asks the API for the caller's own household label; empty
// when the caller is in no household or the read fails.
func (app *App) ownerHouseholdLabel(ctx context.Context) string {
	resp, err := app.api.GetHousehold(ctx)
	if err != nil {
		app.log().Warn("GetHousehold failed while building share panel", "err", err)
		return ""
	}
	return householdLabel(resp)
}

// openHouseholdShareID returns the caller's open household share of one board
// or location from ListShares, 0 when there is none.
func (app *App) openHouseholdShareID(ctx context.Context, targetKind string, targetID int64) int64 {
	resp, err := app.api.ListShares(ctx)
	if err != nil {
		app.log().Warn("ListShares failed while building share panel", "err", err)
		return 0
	}
	for _, row := range resp.GetSharedByMe() {
		if row.GetShareKind() != leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD {
			continue
		}
		if shareTargetKindLabel(row.GetTargetKind()) != targetKind {
			continue
		}
		if shareTargetID(row.GetTargetId(), row.GetBoardId()) == targetID {
			return row.GetHouseholdShareId()
		}
	}
	return 0
}

// boardSharePanel builds the owner's Share panel for one board from fresh API
// state: the board's name, the owner's household label (empty hides the
// household option) and the open household share of the board, plus each
// action's outcome message.
func (app *App) boardSharePanel(ctx context.Context, boardID int64, detail *leaflabapipb.GetBoardDetailResponse, shareErr, shareSuccess, householdErr, householdSuccess string) templ.Component {
	data := pages.BoardSharePanelData{
		BoardID:          boardID,
		BoardName:        sharePanelBoardName(detail),
		Error:            shareErr,
		Success:          shareSuccess,
		HouseholdErr:     householdErr,
		HouseholdSuccess: householdSuccess,
	}
	if data.HouseholdName = app.ownerHouseholdLabel(ctx); data.HouseholdName != "" {
		data.HouseholdShareID = app.openHouseholdShareID(ctx, "board", boardID)
	}
	return pages.BoardSharePanel(data)
}

// locationSharePanel builds the owner's Share panel for one location from
// fresh API state, mirroring boardSharePanel. The panel is empty (renders
// nothing) when the caller is in no household.
func (app *App) locationSharePanel(ctx context.Context, regionID int64, regionName, errMsg, success string) templ.Component {
	data := pages.LocationSharePanelData{
		RegionID:   regionID,
		RegionName: regionName,
		Error:      errMsg,
		Success:    success,
	}
	if data.HouseholdName = app.ownerHouseholdLabel(ctx); data.HouseholdName != "" {
		data.HouseholdShareID = app.openHouseholdShareID(ctx, "location", regionID)
	}
	return pages.LocationSharePanel(data)
}

// handleShareBoardWithHousehold serves POST /boards/{board_id}/share/household,
// the owner's Share-with-household action on one board page (M17-08).
func (app *App) handleShareBoardWithHousehold(w http.ResponseWriter, r *http.Request) {
	boardID, err := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	var householdErr, success string
	if _, err := app.api.ShareBoardWithHousehold(r.Context(), boardID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("board household share refused or failed", "board_id", boardID, "err", err)
		householdErr = householdShareErrorMessage(err)
	} else {
		success = "Board shared with your household. Members can see it and help run it."
		app.log().Info("board shared with household", "board_id", boardID)
	}

	if r.Header.Get("HX-Request") != "true" {
		target := fmt.Sprintf("/boards/%d?tab=%s", boardID, pages.TabShare)
		if householdErr != "" {
			target += "&household_share_error=" + url.QueryEscape(householdErr)
		} else {
			target += "&household_share_success=" + url.QueryEscape(success)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	detail, err := app.api.GetBoardDetail(r.Context(), boardID)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		if status.Code(err) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetBoardDetail failed after household share attempt", "board_id", boardID, "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	if renderErr := app.boardSharePanel(r.Context(), boardID, detail, "", "", householdErr, success).Render(r.Context(), w); renderErr != nil {
		app.log().Error("failed to render board share panel", "board_id", boardID, "err", renderErr)
	}
}

// handleShareRegionWithHousehold serves POST /regions/{region_id}/share/household,
// the owner's Share-with-household action on one location page (M17-08).
func (app *App) handleShareRegionWithHousehold(w http.ResponseWriter, r *http.Request) {
	regionID, err := strconv.ParseInt(r.PathValue("region_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	var householdErr, success string
	if _, err := app.api.ShareRegionWithHousehold(r.Context(), regionID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("location household share refused or failed", "region_id", regionID, "err", err)
		householdErr = householdShareErrorMessage(err)
	} else {
		success = "Location shared with your household. Members can see it and the readings taken there."
		app.log().Info("location shared with household", "region_id", regionID)
	}

	if r.Header.Get("HX-Request") != "true" {
		target := fmt.Sprintf("/regions/%d", regionID)
		if householdErr != "" {
			target += "?household_share_error=" + url.QueryEscape(householdErr)
		} else {
			target += "?household_share_success=" + url.QueryEscape(success)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	regionName := app.locationShareRegionName(r.Context(), regionID)
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	if renderErr := app.locationSharePanel(r.Context(), regionID, regionName, householdErr, success).Render(r.Context(), w); renderErr != nil {
		app.log().Error("failed to render location share panel", "region_id", regionID, "err", renderErr)
	}
}

// handleWithdrawHouseholdShare serves POST /household-shares/{share_id}/withdraw,
// the owner withdrawing one open household share of their board or location
// (M17-08). It re-renders whichever surface submitted the form: the board's
// Share panel, the location's Share panel (both say where they are in hidden
// fields) or the /sharing page's household list.
func (app *App) handleWithdrawHouseholdShare(w http.ResponseWriter, r *http.Request) {
	shareID, err := strconv.ParseInt(r.PathValue("share_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	var actionErr string
	if _, err := app.api.EndHouseholdShare(r.Context(), shareID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("withdraw household share refused or failed", "household_share_id", shareID, "err", err)
		actionErr = endHouseholdShareErrorMessage(err)
	} else {
		app.log().Info("household share withdrawn", "household_share_id", shareID)
	}

	if r.Header.Get("HX-Request") != "true" {
		target := "/sharing"
		if actionErr != "" {
			target += "?error=" + url.QueryEscape(actionErr)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	switch r.Header.Get("HX-Target") {
	case "board-share-panel":
		if boardID, err := strconv.ParseInt(r.FormValue("board_id"), 10, 64); err == nil && boardID > 0 {
			detail, detailErr := app.api.GetBoardDetail(r.Context(), boardID)
			if detailErr != nil {
				if app.redirectToLoginOnUnauthenticated(w, r, detailErr) {
					return
				}
				app.log().Warn("GetBoardDetail failed after household share withdraw", "board_id", boardID, "err", detailErr)
			}
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			if renderErr := app.boardSharePanel(r.Context(), boardID, detail, "", "", actionErr, withdrawSuccess(actionErr)).Render(r.Context(), w); renderErr != nil {
				app.log().Error("failed to render board share panel", "board_id", boardID, "err", renderErr)
			}
			return
		}
	case "location-share-panel":
		if regionID, err := strconv.ParseInt(r.FormValue("region_id"), 10, 64); err == nil && regionID > 0 {
			regionName := app.locationShareRegionName(r.Context(), regionID)
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			if renderErr := app.locationSharePanel(r.Context(), regionID, regionName, actionErr, withdrawSuccess(actionErr)).Render(r.Context(), w); renderErr != nil {
				app.log().Error("failed to render location share panel", "region_id", regionID, "err", renderErr)
			}
			return
		}
	}
	app.renderSharingSectionAfterAction(w, r, sharingSectionHouseholdByMe, actionErr)
}

// withdrawSuccess is the message a panel shows after a successful household
// withdraw, empty when the attempt failed.
func withdrawSuccess(actionErr string) string {
	if actionErr != "" {
		return ""
	}
	return "Withdrawn from your household. Members lose access immediately."
}

// locationShareRegionName reads one location's name from the region tree,
// falling back to a plain id label.
func (app *App) locationShareRegionName(ctx context.Context, regionID int64) string {
	resp, err := app.api.GetRegionTree(ctx, regionID)
	if err != nil {
		return fmt.Sprintf("Location %d", regionID)
	}
	for _, n := range resp.GetRegions() {
		if n.GetRegionId() == regionID && n.GetName() != "" {
			return n.GetName()
		}
	}
	return fmt.Sprintf("Location %d", regionID)
}

// householdShareErrorMessage turns a ShareWithHousehold error into the inline
// message the share panel shows.
func householdShareErrorMessage(err error) string {
	if msg, ok := ownerOnlyRefusalMessage(err); ok {
		return msg
	}
	st := householdStatus(err)
	if st == nil {
		return "Could not share with your household. Try again."
	}
	switch st.Code() {
	case codes.InvalidArgument:
		return "Choose one board or one location to share with your household."
	case codes.FailedPrecondition:
		if strings.Contains(strings.ToLower(st.Message()), "household") {
			return "Join a household before sharing with it."
		}
		return "Sharing with a household is not available right now."
	case codes.AlreadyExists:
		return "This is already shared with your household."
	case codes.PermissionDenied:
		return "Only the owner can share this with their household."
	default:
		return "Could not share with your household. Try again."
	}
}

// endHouseholdShareErrorMessage turns an EndHouseholdShare error into the
// inline message the panel or sharing list shows.
func endHouseholdShareErrorMessage(err error) string {
	if msg, ok := ownerOnlyRefusalMessage(err); ok {
		return msg
	}
	st := householdStatus(err)
	if st == nil {
		return "Could not withdraw the household share. Try again."
	}
	switch st.Code() {
	case codes.NotFound:
		return "That share is no longer open."
	case codes.PermissionDenied:
		return "You cannot end this share."
	default:
		return "Could not withdraw the household share. Try again."
	}
}

// endBoardShareErrorMessage turns an EndBoardShare error into the inline
// message a sharing list shows. NotFound covers a closed share and one the
// caller neither granted nor received.
func endBoardShareErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		return refusal
	}
	if !errors.As(err, &gs) || gs.GRPCStatus() == nil {
		return "Could not end the share. Try again."
	}
	switch gs.GRPCStatus().Code() {
	case codes.NotFound:
		return "That share is no longer open."
	case codes.PermissionDenied:
		return "You cannot end this share."
	default:
		return "Could not end the share. Try again."
	}
}
