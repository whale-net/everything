package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// fakeWorkshopActionsClient records install actions and library/addon edits
// on top of the Workshop page fixture.
type fakeWorkshopActionsClient struct {
	*fakeWorkshopPageClient
	actionErr  error
	installs   []*manmanpb.InstallAddonRequest
	removals   []int64
	resets     []int64
	libUpdates []int64
	edits      []string
}

func (f *fakeWorkshopActionsClient) InstallAddon(ctx context.Context, in *manmanpb.InstallAddonRequest, opts ...grpc.CallOption) (*manmanpb.InstallAddonResponse, error) {
	f.installs = append(f.installs, in)
	if f.actionErr != nil {
		return nil, f.actionErr
	}
	return &manmanpb.InstallAddonResponse{Installation: &manmanpb.WorkshopInstallation{SgcId: in.SgcId, AddonId: in.AddonId}}, nil
}

func (f *fakeWorkshopActionsClient) RemoveInstallation(ctx context.Context, in *manmanpb.RemoveInstallationRequest, opts ...grpc.CallOption) (*manmanpb.RemoveInstallationResponse, error) {
	f.removals = append(f.removals, in.InstallationId)
	return &manmanpb.RemoveInstallationResponse{}, f.actionErr
}

func (f *fakeWorkshopActionsClient) ResetInstallation(ctx context.Context, in *manmanpb.ResetInstallationRequest, opts ...grpc.CallOption) (*manmanpb.ResetInstallationResponse, error) {
	f.resets = append(f.resets, in.InstallationId)
	if f.actionErr != nil {
		return nil, f.actionErr
	}
	return &manmanpb.ResetInstallationResponse{Installation: &manmanpb.WorkshopInstallation{InstallationId: in.InstallationId}}, nil
}

func (f *fakeWorkshopActionsClient) UpdateLibrary(ctx context.Context, in *manmanpb.UpdateLibraryRequest, opts ...grpc.CallOption) (*manmanpb.UpdateLibraryResponse, error) {
	f.libUpdates = append(f.libUpdates, in.LibraryId)
	if f.actionErr != nil {
		return nil, f.actionErr
	}
	return &manmanpb.UpdateLibraryResponse{Library: &manmanpb.WorkshopLibrary{LibraryId: in.LibraryId}}, nil
}

func (f *fakeWorkshopActionsClient) edit(what string) error {
	f.edits = append(f.edits, what)
	return f.actionErr
}

func (f *fakeWorkshopActionsClient) CreateLibrary(ctx context.Context, in *manmanpb.CreateLibraryRequest, opts ...grpc.CallOption) (*manmanpb.CreateLibraryResponse, error) {
	if err := f.edit("create " + in.Name); err != nil {
		return nil, err
	}
	return &manmanpb.CreateLibraryResponse{Library: &manmanpb.WorkshopLibrary{LibraryId: 4, GameId: in.GameId, Name: in.Name}}, nil
}

func (f *fakeWorkshopActionsClient) DeleteLibrary(ctx context.Context, in *manmanpb.DeleteLibraryRequest, opts ...grpc.CallOption) (*manmanpb.DeleteLibraryResponse, error) {
	return &manmanpb.DeleteLibraryResponse{}, f.edit(fmt.Sprintf("delete library %d", in.LibraryId))
}

func (f *fakeWorkshopActionsClient) AddAddonToLibrary(ctx context.Context, in *manmanpb.AddAddonToLibraryRequest, opts ...grpc.CallOption) (*manmanpb.AddAddonToLibraryResponse, error) {
	return &manmanpb.AddAddonToLibraryResponse{}, f.edit(fmt.Sprintf("add addon %d to %d", in.AddonId, in.LibraryId))
}

func (f *fakeWorkshopActionsClient) RemoveAddonFromLibrary(ctx context.Context, in *manmanpb.RemoveAddonFromLibraryRequest, opts ...grpc.CallOption) (*manmanpb.RemoveAddonFromLibraryResponse, error) {
	return &manmanpb.RemoveAddonFromLibraryResponse{}, f.edit(fmt.Sprintf("remove addon %d from %d", in.AddonId, in.LibraryId))
}

func (f *fakeWorkshopActionsClient) AddLibraryReference(ctx context.Context, in *manmanpb.AddLibraryReferenceRequest, opts ...grpc.CallOption) (*manmanpb.AddLibraryReferenceResponse, error) {
	return &manmanpb.AddLibraryReferenceResponse{}, f.edit(fmt.Sprintf("include %d in %d", in.ChildLibraryId, in.ParentLibraryId))
}

func (f *fakeWorkshopActionsClient) RemoveLibraryReference(ctx context.Context, in *manmanpb.RemoveLibraryReferenceRequest, opts ...grpc.CallOption) (*manmanpb.RemoveLibraryReferenceResponse, error) {
	return &manmanpb.RemoveLibraryReferenceResponse{}, f.edit(fmt.Sprintf("exclude %d from %d", in.ChildLibraryId, in.ParentLibraryId))
}

func (f *fakeWorkshopActionsClient) GetAddon(ctx context.Context, in *manmanpb.GetAddonRequest, opts ...grpc.CallOption) (*manmanpb.GetAddonResponse, error) {
	for _, a := range f.addons {
		if a.AddonId == in.AddonId {
			return &manmanpb.GetAddonResponse{Addon: a}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "addon not found")
}

func (f *fakeWorkshopActionsClient) UpdateAddon(ctx context.Context, in *manmanpb.UpdateAddonRequest, opts ...grpc.CallOption) (*manmanpb.UpdateAddonResponse, error) {
	if err := f.edit("rename addon " + in.Name); err != nil {
		return nil, err
	}
	return &manmanpb.UpdateAddonResponse{Addon: &manmanpb.WorkshopAddon{AddonId: in.AddonId, GameId: 1, Name: in.Name}}, nil
}

func (f *fakeWorkshopActionsClient) DeleteAddon(ctx context.Context, in *manmanpb.DeleteAddonRequest, opts ...grpc.CallOption) (*manmanpb.DeleteAddonResponse, error) {
	return &manmanpb.DeleteAddonResponse{}, f.edit(fmt.Sprintf("delete addon %d", in.AddonId))
}

func workshopActionsApp() (*App, *fakeWorkshopActionsClient) {
	workshop, api := buildWorkshopTabsFixture()
	f := &fakeWorkshopActionsClient{fakeWorkshopPageClient: workshop}
	return &App{grpc: &ControlClient{api: api, workshop: f}}, f
}

func postWorkshopAction(t *testing.T, handler http.HandlerFunc, path string, form url.Values, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	handler(w, req)
	return w
}

// Install, retry and remove send the deployment id and swap the Installs
// tab back in place with a toast.
func TestWorkshopInstallActions_SwapInstallsTabInPlace(t *testing.T) {
	app, f := workshopActionsApp()
	cases := []struct {
		name    string
		handler http.HandlerFunc
		form    url.Values
		toast   string
	}{
		{"install", app.handleInstallAddon, url.Values{"deployment_id": {"7"}, "addon_id": {"11"}}, "Install started."},
		{"retry", app.handleResetInstallation, url.Values{"deployment_id": {"7"}, "installation_id": {"100"}}, "Retry started."},
		{"remove", app.handleRemoveInstallation, url.Values{"deployment_id": {"7"}, "installation_id": {"100"}}, "Addon removed."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postWorkshopAction(t, tc.handler, "/workshop/x", tc.form, true)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Empty(t, w.Header().Get("Location"))
			assert.True(t, strings.HasPrefix(strings.TrimSpace(w.Body.String()), `<div id="workshop-tab-panel"`), w.Body.String())
			assert.Contains(t, w.Body.String(), `data-workshop-tab="installs"`)
			assert.Contains(t, w.Header().Get("HX-Trigger"), tc.toast)
		})
	}
	require.Len(t, f.installs, 1)
	assert.Equal(t, int64(7), f.installs[0].SgcId)
	assert.Equal(t, []int64{100}, f.resets)
	assert.Equal(t, []int64{100}, f.removals)
}

// A failed action keeps the user on the Installs tab with the reason on the
// deployment's card.
func TestWorkshopInstallActions_ErrorShowsOnDeploymentCard(t *testing.T) {
	app, f := workshopActionsApp()
	f.actionErr = status.Error(codes.FailedPrecondition, "addon already installed")
	w := postWorkshopAction(t, app.handleInstallAddon, "/workshop/install", url.Values{"deployment_id": {"7"}, "addon_id": {"11"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, "data-workshop-action-error")
	assert.Contains(t, body, "Install failed: addon already installed")
}

// Without htmx the actions return to the Installs tab, not the legacy
// per-config installations page.
func TestWorkshopInstallActions_NonHTMXRedirectsToInstallsTab(t *testing.T) {
	app, _ := workshopActionsApp()
	w := postWorkshopAction(t, app.handleInstallAddon, "/workshop/install", url.Values{"deployment_id": {"7"}, "addon_id": {"11"}}, false)
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/workshop?tab=installs", w.Header().Get("Location"))
}

// A non-htmx action keeps the game the form posted.
func TestWorkshopInstallActions_NonHTMXRedirectKeepsGame(t *testing.T) {
	app, _ := workshopActionsApp()
	w := postWorkshopAction(t, app.handleRemoveInstallation, "/workshop/remove", url.Values{"deployment_id": {"7"}, "installation_id": {"100"}, "game_id": {"1"}}, false)
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/workshop?tab=installs&game_id=1", w.Header().Get("Location"))
}

// A failed card action shows on the card and as a toast too.
func TestWorkshopInstallActions_ErrorAlsoToasts(t *testing.T) {
	app, f := workshopActionsApp()
	f.actionErr = status.Error(codes.Unavailable, "host offline")
	w := postWorkshopAction(t, app.handleRemoveInstallation, "/workshop/remove", url.Values{"deployment_id": {"7"}, "installation_id": {"100"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "data-workshop-action-error")
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Remove failed")
}

// workshopRetryAllApp adds deployment 8 of Vanilla with a failed and an
// installed addon beside deployment 7's failed install.
func workshopRetryAllApp() (*App, *fakeWorkshopActionsClient) {
	workshop, api := buildWorkshopTabsFixture()
	workshop.installations[8] = []*manmanpb.WorkshopInstallation{
		{InstallationId: 101, SgcId: 8, AddonId: 11, Status: "failed"},
		{InstallationId: 102, SgcId: 8, AddonId: 10, Status: "installed"},
	}
	api.deployments = append(api.deployments, &manmanpb.ServerGameConfig{ServerGameConfigId: 8, ServerId: 4, GameConfigId: 3})
	f := &fakeWorkshopActionsClient{fakeWorkshopPageClient: workshop}
	return &App{grpc: &ControlClient{api: api, workshop: f}}, f
}

// Retry all failed resets every failed install of the game, and only those,
// then swaps the tab back with a toast.
func TestWorkshopRetryAllFailed_ResetsEveryFailedInstall(t *testing.T) {
	app, f := workshopRetryAllApp()
	w := postWorkshopAction(t, app.handleResetInstallation, "/workshop/reset", url.Values{"all_failed": {"1"}, "game_id": {"1"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.ElementsMatch(t, []int64{100, 101}, f.resets)
	assert.True(t, strings.HasPrefix(strings.TrimSpace(w.Body.String()), `<div id="workshop-tab-panel"`), w.Body.String())
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Retrying 2 failed installs.")
}

// A failed retry is never hidden: it shows above the list and as a toast.
func TestWorkshopRetryAllFailed_ErrorShownAboveList(t *testing.T) {
	app, f := workshopRetryAllApp()
	f.actionErr = status.Error(codes.FailedPrecondition, "host offline")
	w := postWorkshopAction(t, app.handleResetInstallation, "/workshop/reset", url.Values{"all_failed": {"1"}, "game_id": {"1"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "data-workshop-action-error>Could not retry 2 of 2 failed installs: host offline")
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Could not retry 2 of 2 failed installs")
}

func TestWorkshopRetryAllFailed_NothingFailed(t *testing.T) {
	app, f := workshopRetryAllApp()
	w := postWorkshopAction(t, app.handleResetInstallation, "/workshop/reset", url.Values{"all_failed": {"1"}, "game_id": {"5"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, f.resets)
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Nothing to retry")
}

// The legacy per-config installations page lands on the Installs tab with
// that deployment open.
func TestHandleWorkshopInstallations_RedirectsToInstallsTab(t *testing.T) {
	app, _ := workshopActionsApp()
	for q, want := range map[string]string{
		"config_id=7":     "/workshop?tab=installs&deployment_id=7",
		"deployment_id=8": "/workshop?tab=installs&deployment_id=8",
		"":                "/workshop?tab=installs",
	} {
		w := httptest.NewRecorder()
		app.handleWorkshopInstallations(w, httptest.NewRequest(http.MethodGet, "/workshop/installations?"+q, nil))
		assert.Equal(t, http.StatusSeeOther, w.Code, q)
		assert.Equal(t, want, w.Header().Get("Location"), q)
	}
}

// Plain (non-htmx) library edits land back on the library; a posted
// same-site return_url is honoured and an off-site one is not.
func TestWorkshopLibraryEdit_ReturnsToWorkspace(t *testing.T) {
	app, f := workshopActionsApp()
	cases := []struct {
		returnURL, want string
	}{
		{"", "/workshop?library_id=2"},
		{"/workshop?tab=installs", "/workshop?tab=installs"},
		{"https://evil.example/", "/workshop?library_id=2"},
		{"//evil.example/", "/workshop?library_id=2"},
	}
	for _, tc := range cases {
		form := url.Values{"library_id": {"2"}, "name": {"Essential Maps"}}
		if tc.returnURL != "" {
			form.Set("return_url", tc.returnURL)
		}
		w := postWorkshopAction(t, app.handleUpdateLibrary, "/workshop/update-library", form, false)
		assert.Equal(t, http.StatusSeeOther, w.Code)
		assert.Equal(t, tc.want, w.Header().Get("Location"), "return_url %q", tc.returnURL)
	}
	assert.Len(t, f.libUpdates, len(cases))
}

// Every library edit from the Libraries tab swaps the tab back in place on
// the edited library, with a success toast.
func TestWorkshopLibraryEdits_SwapPaneWithToast(t *testing.T) {
	app, f := workshopActionsApp()
	sel := url.Values{"game_id": {"1"}, "library_id": {"2"}}
	with := func(extra url.Values) url.Values {
		out := url.Values{}
		for k, v := range sel {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	cases := []struct {
		name     string
		handler  http.HandlerFunc
		form     url.Values
		edit     string
		toast    string
		openedID string
	}{
		{"create", app.handleCreateLibrary, url.Values{"game_id": {"1"}, "name": {"Spare Maps"}}, "create Spare Maps", "Created Spare Maps.", "4"},
		{"rename", app.handleUpdateLibrary, with(url.Values{"name": {"Core Maps"}}), "", "Saved Core Maps.", "2"},
		{"delete", app.handleDeleteLibrary, url.Values{"game_id": {"1"}, "library_id": {"4"}}, "delete library 4", "Library deleted.", "2"},
		{"add addon", app.handleAddAddonToLibrary, with(url.Values{"addon_id": {"11"}}), "add addon 11 to 2", "Addon added to the library.", "2"},
		{"remove addon", app.handleRemoveAddonFromLibrary, with(url.Values{"addon_id": {"10"}}), "remove addon 10 from 2", "Addon removed from the library.", "2"},
		{"include", app.handleAddLibraryReference, with(url.Values{"parent_library_id": {"2"}, "child_library_id": {"4"}}), "include 4 in 2", "Library included.", "2"},
		{"exclude", app.handleRemoveLibraryReference, with(url.Values{"parent_library_id": {"2"}, "child_library_id": {"3"}}), "exclude 3 from 2", "Library no longer included.", "2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.edits = nil
			w := postWorkshopAction(t, tc.handler, "/workshop/x", tc.form, true)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			body := w.Body.String()
			assert.True(t, strings.HasPrefix(strings.TrimSpace(body), `<div id="workshop-tab-panel"`), body)
			assert.Contains(t, body, `data-workshop-tab="libraries"`)
			if tc.openedID != "4" {
				assert.Contains(t, body, `data-library-id="`+tc.openedID+`"`)
			}
			trigger := w.Header().Get("HX-Trigger")
			assert.Contains(t, trigger, `"type":"success"`)
			assert.Contains(t, trigger, tc.toast)
			if tc.edit != "" {
				assert.Equal(t, []string{tc.edit}, f.edits)
			}
		})
	}
}

// A failed edit reports the reason as an error toast and never swaps the
// pane.
func TestWorkshopLibraryEdits_ErrorNeverReplacesPane(t *testing.T) {
	app, f := workshopActionsApp()
	f.actionErr = status.Error(codes.PermissionDenied, "not allowed")
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		form    url.Values
	}{
		"add addon":  {app.handleAddAddonToLibrary, url.Values{"game_id": {"1"}, "library_id": {"2"}, "addon_id": {"11"}}},
		"rename":     {app.handleUpdateLibrary, url.Values{"library_id": {"2"}, "name": {"x"}}},
		"create":     {app.handleCreateLibrary, url.Values{"game_id": {"1"}, "name": {"x"}}},
		"addon edit": {app.handleUpdateAddonDetails, url.Values{"addon_id": {"10"}, "name": {"x"}, "view": {"addon"}}},
	} {
		t.Run(name, func(t *testing.T) {
			w := postWorkshopAction(t, tc.handler, "/workshop/x", tc.form, true)
			assert.GreaterOrEqual(t, w.Code, 400)
			assert.Equal(t, "none", w.Header().Get("HX-Reswap"))
			assert.Contains(t, w.Header().Get("HX-Trigger"), `"type":"error"`)
			assert.NotContains(t, w.Body.String(), "workshop-tab-panel")
		})
	}
	// A blank name is refused before any RPC.
	f.actionErr, f.edits = nil, nil
	w := postWorkshopAction(t, app.handleCreateLibrary, "/workshop/create-library", url.Values{"game_id": {"1"}, "name": {"  "}}, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Give the library a name.")
	assert.Empty(t, f.edits)
}

// Edits made on the addon page swap the addon page body back in place.
func TestWorkshopAddonEdits_SwapAddonPage(t *testing.T) {
	app, f := workshopActionsApp()
	w := postWorkshopAction(t, app.handleUpdateAddonDetails, "/workshop/update-addon-details",
		url.Values{"addon_id": {"10"}, "name": {"Essential Map"}, "description": {"d"}, "view": {"addon"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.True(t, strings.HasPrefix(strings.TrimSpace(w.Body.String()), `<div id="workshop-addon-detail"`), w.Body.String())
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Saved Essential Map.")
	assert.Equal(t, []string{"rename addon Essential Map"}, f.edits)

	f.edits = nil
	w = postWorkshopAction(t, app.handleRemoveAddonFromLibrary, "/workshop/remove-addon-from-library",
		url.Values{"addon_id": {"10"}, "library_id": {"2"}, "view": {"addon"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.True(t, strings.HasPrefix(strings.TrimSpace(w.Body.String()), `<div id="workshop-addon-detail"`), w.Body.String())
	assert.Equal(t, []string{"remove addon 10 from 2"}, f.edits)

	// Deleting the addon leaves its page for the game's libraries.
	w = postWorkshopAction(t, app.handleDeleteAddon, "/workshop/delete-addon", url.Values{"addon_id": {"10"}}, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "/workshop?game_id=1", w.Header().Get("HX-Redirect"))
}

// The addon page renders in the workspace shell.
func TestHandleWorkshopAddonDetail_InWorkspaceShell(t *testing.T) {
	app, _ := workshopActionsApp()
	req := httptest.NewRequest(http.MethodGet, "/workshop/addon?addon_id=10", nil)
	w := httptest.NewRecorder()
	app.handleWorkshopAddonDetail(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, `id="app-drawer"`)
	assert.Contains(t, body, `id="workshop-addon-detail"`)
	assert.Contains(t, body, `href="/workshop?game_id=1&amp;library_id=2"`, "the library holding the addon links to it")
}

// The Search tab's fragment lists the game's addons outside the library;
// a plain GET lands on the library.
func TestHandleWorkshopSearch(t *testing.T) {
	app, _ := workshopActionsApp()
	req := httptest.NewRequest(http.MethodGet, "/workshop/search?library_id=2&q=extra", nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	app.handleWorkshopSearch(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "Extra Map")
	assert.Contains(t, w.Body.String(), `hx-post="/workshop/add-addon-to-library"`)
	assert.NotContains(t, w.Body.String(), "<html")

	req = httptest.NewRequest(http.MethodGet, "/workshop/search?library_id=2&q=nothing-matches", nil)
	req.Header.Set("HX-Request", "true")
	w = httptest.NewRecorder()
	app.handleWorkshopSearch(w, req)
	assert.Contains(t, w.Body.String(), "data-workshop-search-empty")

	req = httptest.NewRequest(http.MethodGet, "/workshop/search?library_id=2", nil)
	w = httptest.NewRecorder()
	app.handleWorkshopSearch(w, req)
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/workshop?library_id=2", w.Header().Get("Location"))
}

// The retired library page opens the library on the Libraries tab.
func TestHandleLibraryDetail_RedirectsToLibrariesTab(t *testing.T) {
	app, _ := workshopActionsApp()
	req := httptest.NewRequest(http.MethodGet, "/workshop/library-detail?library_id=2", nil)
	w := httptest.NewRecorder()
	app.handleLibraryDetail(w, req)
	assert.Equal(t, http.StatusMovedPermanently, w.Code)
	assert.Equal(t, "/workshop?library_id=2", w.Header().Get("Location"))
}
