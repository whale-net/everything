package main

import (
	"context"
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
	return &manmanpb.UpdateLibraryResponse{Library: &manmanpb.WorkshopLibrary{LibraryId: in.LibraryId}}, nil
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

// Library edits from the workspace land back on the workspace; a posted
// same-site return_url is honoured and an off-site one is not.
func TestWorkshopLibraryEdit_ReturnsToWorkspace(t *testing.T) {
	app, f := workshopActionsApp()
	cases := []struct {
		returnURL, want string
	}{
		{"", "/workshop"},
		{"/workshop/library-detail?library_id=2", "/workshop/library-detail?library_id=2"},
		{"https://evil.example/", "/workshop"},
		{"//evil.example/", "/workshop"},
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
