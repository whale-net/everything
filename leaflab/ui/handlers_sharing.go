package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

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
		data.SharedWithMe, data.SharedByMe = sharingRows(resp)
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
	panel := pages.BoardSharePanel(pages.BoardSharePanelData{
		BoardID:   boardID,
		BoardName: sharePanelBoardName(detail),
		Error:     shareErr,
		Success:   success,
	})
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
	app.renderSharingSectionAfterAction(w, r, true, actionErr)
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
	app.renderSharingSectionAfterAction(w, r, false, actionErr)
}

// renderSharingSectionAfterAction re-renders one sharing list from fresh
// ListShares state after an end-share action, or redirects back to /sharing
// for a no-JS form post.
func (app *App) renderSharingSectionAfterAction(w http.ResponseWriter, r *http.Request, ownerSection bool, actionErr string) {
	if r.Header.Get("HX-Request") != "true" {
		target := "/sharing"
		if actionErr != "" {
			target += "?error=" + url.QueryEscape(actionErr)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	var sharedWithMe []pages.SharedWithMeRow
	var sharedByMe []pages.SharedByMeRow
	if resp, err := app.api.ListShares(r.Context()); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("ListShares failed after share action", "err", err)
		actionErr = "Could not refresh your shares. Reload the page."
	} else {
		sharedWithMe, sharedByMe = sharingRows(resp)
	}

	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	var renderErr error
	if ownerSection {
		renderErr = pages.SharedByMeSection(sharedByMe, actionErr).Render(r.Context(), w)
	} else {
		renderErr = pages.SharedWithMeSection(sharedWithMe, actionErr).Render(r.Context(), w)
	}
	if renderErr != nil {
		app.log().Error("failed to render sharing section", "err", renderErr)
	}
}

// sharingRows projects the ListShares response into the sharing page's rows.
func sharingRows(resp *leaflabapipb.ListSharesResponse) ([]pages.SharedWithMeRow, []pages.SharedByMeRow) {
	var withMe []pages.SharedWithMeRow
	for _, s := range resp.GetSharedWithMe() {
		withMe = append(withMe, pages.SharedWithMeRow{
			BoardShareID:     s.GetBoardShareId(),
			BoardID:          s.GetBoardId(),
			BoardName:        shareBoardLabel(s.GetBoardName(), s.GetBoardId()),
			OwnerDisplayName: s.GetOwnerDisplayName(),
			ViewOnly:         s.GetViewOnly(),
			Since:            formatShareSince(s.GetSince()),
		})
	}
	var byMe []pages.SharedByMeRow
	for _, s := range resp.GetSharedByMe() {
		byMe = append(byMe, pages.SharedByMeRow{
			BoardShareID:         s.GetBoardShareId(),
			BoardID:              s.GetBoardId(),
			BoardName:            shareBoardLabel(s.GetBoardName(), s.GetBoardId()),
			RecipientDisplayName: s.GetRecipientDisplayName(),
			ViewOnly:             s.GetViewOnly(),
			Since:                formatShareSince(s.GetSince()),
		})
	}
	return withMe, byMe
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

// errHouseholdShareNotImplemented marks the M17-08 scaffold stubs until the
// Implementation lane fills the household share handlers in.
var errHouseholdShareNotImplemented = errors.New("sharing with a household is not implemented yet")

// handleShareBoardWithHousehold serves POST /boards/{board_id}/share/household,
// the owner's Share-with-household action on one board page (M17-08).
func (app *App) handleShareBoardWithHousehold(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdShareNotImplemented.Error(), http.StatusNotImplemented)
}

// handleShareRegionWithHousehold serves POST /regions/{region_id}/share/household,
// the owner's Share-with-household action on one location page (M17-08).
func (app *App) handleShareRegionWithHousehold(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdShareNotImplemented.Error(), http.StatusNotImplemented)
}

// handleWithdrawHouseholdShare serves POST /household-shares/{share_id}/withdraw,
// the owner withdrawing one open household share of their board or location
// (M17-08).
func (app *App) handleWithdrawHouseholdShare(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdShareNotImplemented.Error(), http.StatusNotImplemented)
}

// endBoardShareErrorMessage turns an EndBoardShare error into the inline
// message a sharing list shows. NotFound covers a closed share and one the
// caller neither granted nor received.
func endBoardShareErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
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
