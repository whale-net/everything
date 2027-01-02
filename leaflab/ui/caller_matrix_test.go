package main

// Shared-content caller matrix for the web UI routes that read shared boards.
// Each route is exercised as the owner, an active friend, a former grantee
// and an unrelated user; a route whose declared rule serves shared content
// must have a matrix case, and the build fails for a new route with none.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/whale-net/everything/leaflab/callermatrix"
)

// webSharedReadMatrixCases are the shared-board read routes' caller probes.
var webSharedReadMatrixCases = map[string]func(t *testing.T, kind callermatrix.CallerKind){
	"/":                                   webMatrixHome,
	"/boards":                             webMatrixBoards,
	"/boards/{board_id}":                  webMatrixBoardDetail,
	"GET /boards/{board_id}/dashboard":    webMatrixBoardDashboard,
	"GET /boards/{board_id}/timeline":     webMatrixBoardTimeline,
	"/sensors/{sensor_id}/history":        webMatrixSensorHistory,
	"/sensors/{sensor_id}/history/data":   webMatrixSensorHistory,
	"GET /dashboards/types":               webMatrixSensorTypePicker,
	"GET /dashboards/types/{sensor_type}": webMatrixSensorTypeDashboard,
}

func webMatrixRecorder(t *testing.T, kind callermatrix.CallerKind, handler func(*App, http.ResponseWriter, *http.Request), req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	switch kind {
	case callermatrix.Friend:
		app := recipientSharedApp(newRecipientSharedBoardFake(true))
		return recipientSharedGet(t, app, func(w http.ResponseWriter, r *http.Request) { handler(app, w, r) }, req)
	case callermatrix.FormerGrantee, callermatrix.Unrelated:
		app := recipientSharedApp(newRecipientSharedBoardFake(false))
		return recipientSharedGet(t, app, func(w http.ResponseWriter, r *http.Request) { handler(app, w, r) }, req)
	}
	t.Fatalf("no recipient fake for %s", kind)
	return nil
}

func webMatrixLeakFree(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String()
	for _, secret := range []string{recipientSharedBoardName, recipientSharedOwnerName, "canopy-temp", "soil-temp", recipientSharedOwnerEmail} {
		assert.NotContains(t, body, secret, "non-owner route leaks shared content")
	}
}

func webMatrixOwner(t *testing.T, pattern string) {
	t.Helper()
	if pattern == "/" {
		api := newTwoOwnerUIAPI()
		rec := twoOwnerCall(t, api, (*App).handleHome, twoOwnerAlpha, http.MethodGet, "/", nil, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		return
	}
	fn, ok := twoOwnerRouteCases[pattern]
	require.Truef(t, ok, "owner route case missing for %s", pattern)
	fn(t)
}

func webMatrixHome(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		webMatrixOwner(t, "/")
		return
	}
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleHome(w, r) }, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	webMatrixLeakFree(t, rec)
}

func webMatrixBoards(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		twoOwnerBoardsList(t)
		return
	}
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleBoards(w, r) }, httptest.NewRequest(http.MethodGet, "/boards", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	switch kind {
	case callermatrix.Friend:
		assert.Contains(t, body, recipientSharedBoardName)
		assert.Contains(t, body, "shared by "+recipientSharedOwnerName)
	default:
		webMatrixLeakFree(t, rec)
	}
}

func webMatrixBoardDetail(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		twoOwnerBoardDetail(t)
		return
	}
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleBoardDetail(w, r) }, newBoardDetailRequest("7"))
	switch kind {
	case callermatrix.Friend:
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, recipientSharedOwnerName)
		assertRecipientSharedOwnerSecretsAbsent(t, body)
		assertNoRecipientSharedOwnerControls(t, body)
	default:
		assert.Equal(t, http.StatusNotFound, rec.Code)
		webMatrixLeakFree(t, rec)
	}
}

func webMatrixBoardDashboard(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		twoOwnerBoardDashboard(t)
		return
	}
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleBoardDashboard(w, r) },
		newBoardDashboardReq("/boards/7/dashboard?sensors=all", "7"))
	switch kind {
	case callermatrix.Friend:
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, recipientSharedOwnerName)
		assertRecipientSharedOwnerSecretsAbsent(t, body)
	default:
		assert.Equal(t, http.StatusNotFound, rec.Code)
		webMatrixLeakFree(t, rec)
	}
}

func webMatrixBoardTimeline(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		twoOwnerBoardTimeline(t)
		return
	}
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleSensorTimeline(w, r) }, newBoardDetailRequest("7"))
	switch kind {
	case callermatrix.Friend:
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, "Shared by "+recipientSharedOwnerName)
		assertRecipientSharedOwnerSecretsAbsent(t, body)
	default:
		assert.Equal(t, http.StatusNotFound, rec.Code)
		webMatrixLeakFree(t, rec)
	}
}

func webMatrixSensorHistory(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		twoOwnerSensorHistory(t)
		return
	}
	req := httptest.NewRequest(http.MethodGet, "/sensors/10/history?sensor_name=canopy-temp&board_id=7", nil)
	req.SetPathValue("sensor_id", "10")
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleSensorHistory(w, r) }, req)
	switch kind {
	case callermatrix.Friend:
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, "canopy-temp")
		assert.Contains(t, body, recipientSharedOwnerName)
		assertRecipientSharedOwnerSecretsAbsent(t, body)
	default:
		assert.Equal(t, http.StatusNotFound, rec.Code)
		webMatrixLeakFree(t, rec)
	}
}

func webMatrixSensorTypePicker(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		twoOwnerSensorTypes(t)
		return
	}
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleSensorTypePicker(w, r) },
		httptest.NewRequest(http.MethodGet, "/dashboards/types", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	if kind == callermatrix.Friend {
		assert.Contains(t, rec.Body.String(), `href="/dashboards/types/temperature"`)
	} else {
		webMatrixLeakFree(t, rec)
		assert.NotContains(t, rec.Body.String(), `href="/dashboards/types/temperature"`)
	}
}

func webMatrixSensorTypeDashboard(t *testing.T, kind callermatrix.CallerKind) {
	if kind == callermatrix.Owner {
		twoOwnerSensorTypes(t)
		return
	}
	req := httptest.NewRequest(http.MethodGet, "/dashboards/types/temperature", nil)
	req.SetPathValue("sensor_type", "temperature")
	rec := webMatrixRecorder(t, kind, func(app *App, w http.ResponseWriter, r *http.Request) { app.handleSensorTypeDashboard(w, r) }, req)
	require.Equal(t, http.StatusOK, rec.Code)
	if kind == callermatrix.Friend {
		assert.Contains(t, rec.Body.String(), "canopy-temp")
		assert.Contains(t, rec.Body.String(), recipientSharedOwnerName)
	} else {
		webMatrixLeakFree(t, rec)
	}
}

// TestWebCallerMatrix_SharedReadRoutes runs every shared-board read route for
// all four caller kinds and fails when a shared-read route has no case.
func TestWebCallerMatrix_SharedReadRoutes(t *testing.T) {
	for pattern, rule := range webAccessRules {
		if rule.Shared != webSharedBoardRead {
			continue
		}
		if _, ok := webSharedReadMatrixCases[pattern]; !ok {
			t.Errorf("shared-board read route %q has no caller-matrix case", pattern)
		}
	}
	for pattern := range webSharedReadMatrixCases {
		rule, ok := webAccessRules[pattern]
		if !ok {
			t.Errorf("caller-matrix case %q matches no access rule", pattern)
			continue
		}
		if rule.Shared != webSharedBoardRead {
			t.Errorf("caller-matrix case %q declares shared rule %q, want %q", pattern, rule.Shared, webSharedBoardRead)
		}
		for _, kind := range callermatrix.Callers() {
			t.Run(pattern+"/"+string(kind), func(t *testing.T) {
				webSharedReadMatrixCases[pattern](t, kind)
			})
		}
	}
}

// supportViewRouteRequests are the path values for every support-view route
// pattern. Every webSupportView route must have one so a new support-view
// route cannot skip the support-access matrix.
var supportViewRouteRequests = map[string]string{
	"GET /support/{access_id}":                                  "/support/7",
	"GET /support/{access_id}/boards":                           "/support/7/boards",
	"GET /support/{access_id}/boards/{board_id}":                "/support/7/boards/11",
	"GET /support/{access_id}/boards/{board_id}/events":         "/support/7/boards/11/events",
	"GET /support/{access_id}/boards/{board_id}/dashboard":      "/support/7/boards/11/dashboard",
	"GET /support/{access_id}/boards/{board_id}/timeline":       "/support/7/boards/11/timeline",
	"GET /support/{access_id}/sensors/{sensor_id}/history":      "/support/7/sensors/12/history",
	"GET /support/{access_id}/sensors/{sensor_id}/history/data": "/support/7/sensors/12/history/data",
	"GET /support/{access_id}/regions":                          "/support/7/regions",
	"GET /support/{access_id}/regions/{region_id}":              "/support/7/regions/21",
	"GET /support/{access_id}/regions/{region_id}/dashboard":    "/support/7/regions/21/dashboard",
	"GET /support/{access_id}/dashboards/types":                 "/support/7/dashboards/types",
	"GET /support/{access_id}/dashboards/types/{sensor_type}":   "/support/7/dashboards/types/temperature",
}

func supportViewRoutePathValues(pattern string) map[string]string {
	values := map[string]string{"access_id": "7"}
	if strings.Contains(pattern, "{board_id}") {
		values["board_id"] = "11"
	}
	if strings.Contains(pattern, "{sensor_id}") {
		values["sensor_id"] = "12"
	}
	if strings.Contains(pattern, "{region_id}") {
		values["region_id"] = "21"
	}
	if strings.Contains(pattern, "{sensor_type}") {
		values["sensor_type"] = "temperature"
	}
	return values
}

// TestWebSupportAccess_SupportViewRouteMatrix exercises every support-view
// route as an admin with an active support access, an ended/expired one, one
// for a different user or access id, and none.
func TestWebSupportAccess_SupportViewRouteMatrix(t *testing.T) {
	for pattern, rule := range webSupportRules {
		if rule != webSupportView {
			continue
		}
		if _, ok := supportViewRouteRequests[pattern]; !ok {
			t.Errorf("support-view route %q has no support-access matrix request", pattern)
		}
	}
	for pattern := range supportViewRouteRequests {
		if webSupportRules[pattern] != webSupportView {
			t.Errorf("support matrix request %q is not declared a support-view route", pattern)
		}
	}
	now := time.Now().UTC()
	endedAt := now.Add(-time.Minute)
	inactive := map[string]func(*supportViewFake){
		string(callermatrix.SupportEnded): func(f *supportViewFake) {
			a := supportViewActiveAccess(7, "Bob Jones")
			a.EndedAt = timestamppb.New(endedAt)
			f.active = a
		},
		"expired": func(f *supportViewFake) {
			a := supportViewActiveAccess(7, "Bob Jones")
			a.ExpiresAt = timestamppb.New(endedAt)
			f.active = a
		},
		string(callermatrix.SupportOtherUser): func(f *supportViewFake) {
			f.active = supportViewActiveAccess(8, "Someone Else")
		},
		"role lost": func(f *supportViewFake) {
			f.activeErr = status.Error(codes.PermissionDenied, "caller does not hold the admin role")
		},
		string(callermatrix.SupportNone): func(f *supportViewFake) { f.active = nil },
	}
	for pattern, path := range supportViewRouteRequests {
		t.Run(pattern, func(t *testing.T) {
			t.Run(string(callermatrix.SupportActive), func(t *testing.T) {
				fake := newSupportViewFake()
				app := newSupportViewApp(fake)
				req := supportViewRequestFor(path, supportViewRoutePathValues(pattern))
				r, sv, ok := app.supportViewRequest(httptest.NewRecorder(), req)
				require.True(t, ok, "active support access must allow %s", pattern)
				require.NotNil(t, sv)
				md, _ := metadata.FromOutgoingContext(r.Context())
				assert.Equal(t, []string{"7"}, md.Get(supportAccessMetadataKey),
					"support view request must carry its access id for %s", pattern)
			})
			for name, setup := range inactive {
				t.Run(name, func(t *testing.T) {
					fake := newSupportViewFake()
					setup(fake)
					app := newSupportViewApp(fake)
					rec := httptest.NewRecorder()
					req := supportViewRequestFor(path, supportViewRoutePathValues(pattern))
					r, sv, ok := app.supportViewRequest(rec, req)
					require.False(t, ok, "%s must not open %s", name, pattern)
					require.Nil(t, sv)
					assert.Equal(t, http.StatusNotFound, rec.Code)
					assert.NotContains(t, rec.Body.String(), "Bob Jones")
					assert.Empty(t, fake.recordedMDs(), "no content read may run for an inactive support access")
					assert.Nil(t, r)
				})
			}
		})
	}
}

// TestWebSupportAccess_OrdinaryRoutesNeverAttachMetadata checks every
// ordinary route keeps answering as if no support access existed: the only
// handlers that attach support-access metadata are the support-view handlers.
func TestWebSupportAccess_OrdinaryRoutesNeverAttachMetadata(t *testing.T) {
	for pattern, rule := range webSupportRules {
		if strings.HasPrefix(pattern, "GET /support/") && rule != webSupportView {
			t.Errorf("support-view route %q is not declared webSupportView", pattern)
		}
	}
	assertCommonSupportMetadataSources(t)
}

// TestWebCallerMatrix_EverySharedRouteDeclaresRule: every route whose shared
// rule is not public/admin/owner-only/caller-own is a shared-content route and
// must be named by a caller-matrix test, so a new shared route cannot skip it.
func TestWebCallerMatrix_EverySharedRouteDeclaresRule(t *testing.T) {
	cases := map[string]bool{
		"GET /boards/{board_id}/events":              true, // recipient_shared_board_test.go live-stream cases
		"GET /api/v1/export":                         true, // export_owner / handlers_export_integration tests
		"GET /sharing":                               true, // handlers_sharing_test.go both directions
		"POST /boards/{board_id}/share":              true,
		"POST /shares/{share_id}/withdraw":           true,
		"POST /shares/{share_id}/remove":             true,
		"POST /boards/{board_id}/share/household":    true, // M17-08 household share, web sign-in only owner action
		"POST /regions/{region_id}/share/household":  true, // M17-08 household location share, web sign-in only owner action
		"POST /household-shares/{share_id}/withdraw": true, // M17-08 household share withdraw, web sign-in only owner action
	}
	for pattern, rule := range webAccessRules {
		switch rule.Shared {
		case webSharedBoardRead:
			if _, ok := webSharedReadMatrixCases[pattern]; !ok {
				t.Errorf("shared-board read route %q has no caller-matrix case", pattern)
			}
		case webSharedBoardStream, webSharedExportOptIn, webSharedShares:
			if !cases[pattern] {
				t.Errorf("shared route %q has no caller-matrix coverage", pattern)
			}
		case webSharedBoardWrite:
			if !strings.HasPrefix(pattern, "POST ") {
				t.Errorf("shared-board write rule on non-POST route %q", pattern)
			}
		}
	}
}
