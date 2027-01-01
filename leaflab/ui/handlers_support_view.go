package main

import (
	"context"
	"net/http"
	"strconv"

	"google.golang.org/grpc/metadata"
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

// supportViewNotImplemented is the scaffold placeholder for the support-view
// page handlers until Implementation fills them in.
func supportViewNotImplemented(w http.ResponseWriter) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

// handleSupportViewHome serves GET /support/{access_id}: the target's home
// view under support access.
func (app *App) handleSupportViewHome(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewBoards serves GET /support/{access_id}/boards: the target's
// boards list under support access.
func (app *App) handleSupportViewBoards(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewBoardDetail serves GET /support/{access_id}/boards/{board_id}:
// the target's board detail, including its configuration and firmware status,
// under support access.
func (app *App) handleSupportViewBoardDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewBoardDashboard serves
// GET /support/{access_id}/boards/{board_id}/dashboard under support access.
func (app *App) handleSupportViewBoardDashboard(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewSensorTimeline serves
// GET /support/{access_id}/boards/{board_id}/timeline under support access.
func (app *App) handleSupportViewSensorTimeline(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewSensorHistory serves
// GET /support/{access_id}/sensors/{sensor_id}/history under support access.
func (app *App) handleSupportViewSensorHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewSensorHistoryData serves
// GET /support/{access_id}/sensors/{sensor_id}/history/data under support access.
func (app *App) handleSupportViewSensorHistoryData(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewRegions serves GET /support/{access_id}/regions: the
// target's locations under support access.
func (app *App) handleSupportViewRegions(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewRegionDetail serves
// GET /support/{access_id}/regions/{region_id} under support access.
func (app *App) handleSupportViewRegionDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewRegionDashboard serves
// GET /support/{access_id}/regions/{region_id}/dashboard under support access.
func (app *App) handleSupportViewRegionDashboard(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewSensorTypePicker serves
// GET /support/{access_id}/dashboards/types under support access.
func (app *App) handleSupportViewSensorTypePicker(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}

// handleSupportViewSensorTypeDashboard serves
// GET /support/{access_id}/dashboards/types/{sensor_type} under support access.
func (app *App) handleSupportViewSensorTypeDashboard(w http.ResponseWriter, r *http.Request) {
	if _, ok := supportAccessIDFromPath(w, r); !ok {
		return
	}
	supportViewNotImplemented(w)
}
