package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"google.golang.org/grpc/metadata"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
)

// supportAccessMetadataKey is the gRPC metadata key leaflab-api honours only
// from the web UI's own login client. Only the /support/{access_id} handlers
// attach it, so every other page in the same session stays unaffected.
const supportAccessMetadataKey = "x-leaflab-support-access"

// withSupportAccessMetadata attaches the active support access id to ctx so
// the downstream leaflab-api call resolves that access through the one access
// rule.
func withSupportAccessMetadata(ctx context.Context, accessID int64) context.Context {
	return metadata.AppendToOutgoingContext(ctx, supportAccessMetadataKey, strconv.FormatInt(accessID, 10))
}

// supportViewState is the request-scoped support view: the active access id,
// whose content is being viewed, when it ends, and the URL prefix its pages
// and links live under.
type supportViewState struct {
	AccessID   int64
	TargetName string
	EndsAt     string
	Prefix     string
}

type supportViewContextKey struct{}

func withSupportView(ctx context.Context, sv *supportViewState) context.Context {
	return context.WithValue(ctx, supportViewContextKey{}, sv)
}

func supportViewFromContext(ctx context.Context) *supportViewState {
	sv, _ := ctx.Value(supportViewContextKey{}).(*supportViewState)
	return sv
}

// supportLayout adds the support banner and prefix to a page layout when the
// request is a support view. Ordinary pages pass through unchanged.
func (app *App) supportLayout(ctx context.Context, layout components.LayoutData) components.LayoutData {
	sv := supportViewFromContext(ctx)
	if sv == nil {
		return layout
	}
	layout.SupportBanner = pages.SupportBanner(pages.SupportBannerData{
		AccessID:   sv.AccessID,
		TargetName: sv.TargetName,
		EndsAt:     sv.EndsAt,
	})
	layout.SupportPrefix = sv.Prefix
	layout.SupportNotice = nil
	return layout
}

// supportAccessIDFromPath parses the /support/{access_id} path value,
// answering not-found for anything malformed or non-positive.
func supportAccessIDFromPath(w http.ResponseWriter, r *http.Request) (int64, bool) {
	accessID, err := strconv.ParseInt(r.PathValue("access_id"), 10, 64)
	if err != nil || accessID <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return accessID, true
}

// supportViewRequest validates the path access against the caller's active
// support access and returns the request carrying that access's metadata. Any
// ended, expired, missing or mismatched access is not-found.
func (app *App) supportViewRequest(w http.ResponseWriter, r *http.Request) (*http.Request, *supportViewState, bool) {
	accessID, ok := supportAccessIDFromPath(w, r)
	if !ok {
		return nil, nil, false
	}
	resp, err := app.api.GetActiveSupportAccess(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return nil, nil, false
		}
		if supportAccessNotFound(err) {
			http.NotFound(w, r)
			return nil, nil, false
		}
		app.log().Warn("GetActiveSupportAccess failed for support view", "support_access_id", accessID, "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return nil, nil, false
	}
	sa := resp.GetSupportAccess()
	if !supportAccessIsActive(sa, accessID, time.Now()) {
		http.NotFound(w, r)
		return nil, nil, false
	}

	sv := &supportViewState{
		AccessID:   accessID,
		TargetName: supportTargetName(sa),
		EndsAt:     supportAccessEndsAt(app, r.Context(), sa),
		Prefix:     fmt.Sprintf("/support/%d", accessID),
	}
	ctx := withSupportAccessMetadata(r.Context(), accessID)
	ctx = withSupportView(ctx, sv)
	return r.WithContext(ctx), sv, true
}

func supportAccessIsActive(sa *leaflabapipb.SupportAccess, accessID int64, now time.Time) bool {
	if sa == nil || sa.GetSupportAccessId() != accessID {
		return false
	}
	if sa.GetEndedAt() != nil {
		return false
	}
	if exp := sa.GetExpiresAt(); exp != nil && !exp.AsTime().After(now) {
		return false
	}
	return true
}

func supportTargetName(sa *leaflabapipb.SupportAccess) string {
	if name := sa.GetTargetDisplayName(); name != "" {
		return name
	}
	return "this user"
}

func supportAccessEndsAt(app *App, ctx context.Context, sa *leaflabapipb.SupportAccess) string {
	exp := sa.GetExpiresAt()
	if exp == nil {
		return ""
	}
	_, loc := app.userTimeZone(ctx)
	return exp.AsTime().In(loc).Format("Mon 2 Jan 15:04 MST")
}

// handleSupportViewHome serves GET /support/{access_id}: the target's home
// view under support access.
func (app *App) handleSupportViewHome(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleHome(w, r)
}

// handleSupportViewBoards serves GET /support/{access_id}/boards: the target's
// boards list under support access.
func (app *App) handleSupportViewBoards(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleBoards(w, r)
}

// handleSupportViewBoardDetail serves GET /support/{access_id}/boards/{board_id}:
// the target's board detail, including its configuration and firmware status,
// under support access.
func (app *App) handleSupportViewBoardDetail(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleBoardDetail(w, r)
}

// handleSupportViewBoardDashboard serves
// GET /support/{access_id}/boards/{board_id}/dashboard under support access.
func (app *App) handleSupportViewBoardDashboard(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleBoardDashboard(w, r)
}

// handleSupportViewSensorTimeline serves
// GET /support/{access_id}/boards/{board_id}/timeline under support access.
func (app *App) handleSupportViewSensorTimeline(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleSensorTimeline(w, r)
}

// handleSupportViewSensorHistory serves
// GET /support/{access_id}/sensors/{sensor_id}/history under support access.
func (app *App) handleSupportViewSensorHistory(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleSensorHistory(w, r)
}

// handleSupportViewSensorHistoryData serves
// GET /support/{access_id}/sensors/{sensor_id}/history/data under support access.
func (app *App) handleSupportViewSensorHistoryData(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleSensorHistoryData(w, r)
}

// handleSupportViewRegions serves GET /support/{access_id}/regions: the
// target's locations under support access.
func (app *App) handleSupportViewRegions(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleRegions(w, r)
}

// handleSupportViewRegionDetail serves
// GET /support/{access_id}/regions/{region_id} under support access.
func (app *App) handleSupportViewRegionDetail(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleRegionDetail(w, r)
}

// handleSupportViewRegionDashboard serves
// GET /support/{access_id}/regions/{region_id}/dashboard under support access.
func (app *App) handleSupportViewRegionDashboard(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleLocationDashboard(w, r)
}

// handleSupportViewSensorTypePicker serves
// GET /support/{access_id}/dashboards/types under support access.
func (app *App) handleSupportViewSensorTypePicker(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleSensorTypePicker(w, r)
}

// handleSupportViewSensorTypeDashboard serves
// GET /support/{access_id}/dashboards/types/{sensor_type} under support access.
func (app *App) handleSupportViewSensorTypeDashboard(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleSensorTypeDashboard(w, r)
}
