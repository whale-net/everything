package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Guards the Workshop Host cache tab: one addon's cache entries from
// ListAddonCacheEntries, each row's freshness, and per-row Verify (pending
// row that polls for the result) and Evict.
//
// fakeWorkshopCacheClient overrides only the RPCs the cache tab and its row
// endpoints reach; any other call panics on the nil embedded interface.
type fakeWorkshopCacheClient struct {
	manmanpb.WorkshopServiceClient

	addons     []*manmanpb.WorkshopAddon
	entries    []*manmanpb.WorkshopCacheEntry
	entriesErr error
	listCalls  []int64

	verifyResp  *manmanpb.VerifyCacheEntryResponse
	verifyErr   error
	verifyCalls []*manmanpb.VerifyCacheEntryRequest

	evictErr   error
	evictCalls []int64
}

func (f *fakeWorkshopCacheClient) ListAddons(ctx context.Context, in *manmanpb.ListAddonsRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonsResponse, error) {
	return &manmanpb.ListAddonsResponse{Addons: f.addons}, nil
}

func (f *fakeWorkshopCacheClient) ListAddonCacheEntries(ctx context.Context, in *manmanpb.ListAddonCacheEntriesRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonCacheEntriesResponse, error) {
	f.listCalls = append(f.listCalls, in.AddonId)
	if f.entriesErr != nil {
		return nil, f.entriesErr
	}
	return &manmanpb.ListAddonCacheEntriesResponse{Entries: f.entries}, nil
}

func (f *fakeWorkshopCacheClient) VerifyCacheEntry(ctx context.Context, in *manmanpb.VerifyCacheEntryRequest, opts ...grpc.CallOption) (*manmanpb.VerifyCacheEntryResponse, error) {
	f.verifyCalls = append(f.verifyCalls, in)
	if f.verifyErr != nil {
		return nil, f.verifyErr
	}
	return f.verifyResp, nil
}

func (f *fakeWorkshopCacheClient) EvictCacheEntry(ctx context.Context, in *manmanpb.EvictCacheEntryRequest, opts ...grpc.CallOption) (*manmanpb.EvictCacheEntryResponse, error) {
	f.evictCalls = append(f.evictCalls, in.CacheEntryId)
	if f.evictErr != nil {
		return nil, f.evictErr
	}
	return &manmanpb.EvictCacheEntryResponse{Evicted: true}, nil
}

func newWorkshopCacheTestApp(workshop *fakeWorkshopCacheClient) *App {
	return &App{grpc: &ControlClient{api: &fakeManManAPIClient{}, workshop: workshop}}
}

// cacheFixture is addon 42 with a verified entry on two hosts and an
// unverified one.
func cacheFixture() *fakeWorkshopCacheClient {
	hourAgo := time.Now().Add(-3 * time.Hour).Unix()
	return &fakeWorkshopCacheClient{
		addons: []*manmanpb.WorkshopAddon{{AddonId: 41, Name: "First Addon"}, {AddonId: 42, Name: "Test Addon"}},
		entries: []*manmanpb.WorkshopCacheEntry{
			{
				CacheEntryId: 2, ContentVersion: "v2-content-address", SizeBytes: 4404019, LastVerifiedAt: hourAgo,
				Hosts: []*manmanpb.WorkshopCacheHost{{ServerId: 1, ServerName: "host-01"}, {ServerId: 3, ServerName: "host-03"}},
			},
			{CacheEntryId: 1, ContentVersion: "v1-content-address", SizeBytes: 98304},
		},
	}
}

func getCacheTab(t *testing.T, app *App, query string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/workshop?tab=cache"+query, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "workshop-tab-panel")
	w := httptest.NewRecorder()
	app.handleWorkshopPage(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return w.Body.String()
}

func postCacheRow(t *testing.T, app *App, handler func(*App, http.ResponseWriter, *http.Request), route string, htmx bool, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	handler(app, w, req)
	return w
}

func cacheRowForm(addonID, entryID string) url.Values {
	return url.Values{"addon_id": {addonID}, "cache_entry_id": {entryID}}
}

func pollCacheRow(t *testing.T, app *App, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/workshop/cache?"+query, nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	app.handleWorkshopCache(w, req)
	return w
}

func TestWorkshopCacheTab_ListsSelectedAddonsEntries(t *testing.T) {
	f := cacheFixture()
	body := getCacheTab(t, newWorkshopCacheTestApp(f), "&addon_id=42")

	assert.Equal(t, []int64{42}, f.listCalls, "entries come from the per-addon cache read")
	for _, want := range []string{"v2-content-address", "v1-content-address", "host-01, host-03", "4.2 MB", "96 KB", `id="workshop-cache-entry-2"`} {
		assert.Contains(t, body, want)
	}
	assert.Contains(t, body, `<option value="42" selected>Test Addon</option>`)
}

func TestWorkshopCacheTab_DefaultsToFirstAddon(t *testing.T) {
	f := cacheFixture()
	body := getCacheTab(t, newWorkshopCacheTestApp(f), "")
	assert.Equal(t, []int64{41}, f.listCalls)
	assert.Contains(t, body, `<option value="41" selected>First Addon</option>`)
}

func TestWorkshopCacheTab_FreshnessVerifiedAgoOrNotChecked(t *testing.T) {
	body := getCacheTab(t, newWorkshopCacheTestApp(cacheFixture()), "&addon_id=42")
	assert.Contains(t, body, "verified 3h ago")
	assert.Contains(t, body, "Not checked")
	assert.NotContains(t, body, "never verified")
}

func TestWorkshopCacheTab_NoFleetWideStaleOrRefreshControls(t *testing.T) {
	body := getCacheTab(t, newWorkshopCacheTestApp(cacheFixture()), "&addon_id=42")
	for _, banned := range []string{"Refresh", "stale", "Stale", "Steam has", "<th>Addon</th>"} {
		assert.NotContains(t, body, banned)
	}
}

func TestWorkshopCacheTab_UncachedAddon_EmptyState(t *testing.T) {
	f := cacheFixture()
	f.entries = nil
	body := getCacheTab(t, newWorkshopCacheTestApp(f), "&addon_id=42")
	assert.Contains(t, body, "Nothing is cached for this addon yet.")
}

func TestWorkshopCacheTab_EvictConfirmsNamingContentVersion(t *testing.T) {
	body := getCacheTab(t, newWorkshopCacheTestApp(cacheFixture()), "&addon_id=42")
	assert.Contains(t, body, `hx-confirm="Evict v1-content-address from the cache? The next install downloads it fresh."`)
}

func TestHandleWorkshopCacheVerify_DispatchedRendersPendingPollingRow(t *testing.T) {
	f := cacheFixture()
	f.verifyResp = &manmanpb.VerifyCacheEntryResponse{Dispatched: true, ServerId: 3, Status: "dispatched"}
	before := time.Now().Unix()
	w := postCacheRow(t, newWorkshopCacheTestApp(f), (*App).handleWorkshopCacheVerify, "/workshop/cache/verify", true, cacheRowForm("42", "2"))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, f.verifyCalls, 1)
	assert.Equal(t, int64(2), f.verifyCalls[0].CacheEntryId)
	assert.Equal(t, int64(0), f.verifyCalls[0].ServerId, "control-api picks the host")

	body := w.Body.String()
	assert.True(t, strings.HasPrefix(strings.TrimSpace(body), `<tr id="workshop-cache-entry-2"`), "only the row is returned: %s", body)
	assert.Contains(t, body, "Verifying")
	assert.Contains(t, body, "on host-03")
	assert.Contains(t, body, `hx-trigger="every 3s"`)
	assert.Contains(t, body, "/workshop/cache?addon_id=42&amp;cache_entry_id=2&amp;verify_since=")
	assert.Contains(t, body, "&amp;server_id=3")
	assert.Contains(t, body, `class="btn btn-sm btn-soft btn-success" disabled`, "Verify is disabled while pending")

	var since int64
	_, err := fmt.Sscanf(body[strings.Index(body, "verify_since=")+len("verify_since="):], "%d", &since)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, since, before)
}

func TestHandleWorkshopCacheVerify_NoHostAvailableShownOnRow(t *testing.T) {
	f := cacheFixture()
	f.verifyResp = &manmanpb.VerifyCacheEntryResponse{Dispatched: false, Status: "no_host_available"}
	w := postCacheRow(t, newWorkshopCacheTestApp(f), (*App).handleWorkshopCacheVerify, "/workshop/cache/verify", true, cacheRowForm("42", "1"))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "No host available")
	assert.NotContains(t, w.Body.String(), "hx-trigger", "nothing to poll for")
}

func TestHandleWorkshopCacheVerify_RPCErrorToastsWithoutSwap(t *testing.T) {
	f := cacheFixture()
	f.verifyErr = status.Error(codes.Unavailable, "control-api down")
	w := postCacheRow(t, newWorkshopCacheTestApp(f), (*App).handleWorkshopCacheVerify, "/workshop/cache/verify", true, cacheRowForm("42", "2"))

	assert.GreaterOrEqual(t, w.Code, 400)
	assert.Equal(t, "none", w.Header().Get("HX-Reswap"))
	assert.Contains(t, w.Header().Get("HX-Trigger"), `"type":"error"`)
	assert.Contains(t, w.Header().Get("HX-Trigger"), "verify this cache entry")
}

func TestHandleWorkshopCacheVerify_PlainPostRedirectsToTab(t *testing.T) {
	f := cacheFixture()
	f.verifyResp = &manmanpb.VerifyCacheEntryResponse{Dispatched: true, ServerId: 3}
	w := postCacheRow(t, newWorkshopCacheTestApp(f), (*App).handleWorkshopCacheVerify, "/workshop/cache/verify", false, cacheRowForm("42", "2"))
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/workshop?tab=cache&addon_id=42", w.Header().Get("Location"))
}

func TestHandleWorkshopCacheVerify_BadInput(t *testing.T) {
	app := newWorkshopCacheTestApp(cacheFixture())
	w := postCacheRow(t, app, (*App).handleWorkshopCacheVerify, "/workshop/cache/verify", true, cacheRowForm("42", "abc"))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req := httptest.NewRequest(http.MethodGet, "/workshop/cache/verify", nil)
	rec := httptest.NewRecorder()
	app.handleWorkshopCacheVerify(rec, req)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestHandleWorkshopCache_PollStillPendingKeepsPolling(t *testing.T) {
	f := cacheFixture()
	since := time.Now().Unix()
	f.entries[0].LastVerifiedAt = since - 3600
	w := pollCacheRow(t, newWorkshopCacheTestApp(f), fmt.Sprintf("addon_id=42&cache_entry_id=2&verify_since=%d&server_id=3", since))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Verifying")
	assert.Contains(t, w.Body.String(), `hx-trigger="every 3s"`)
	assert.Empty(t, w.Header().Get("HX-Trigger"))
}

func TestHandleWorkshopCache_PollResultArrivedShowsFreshnessAndStops(t *testing.T) {
	f := cacheFixture()
	since := time.Now().Add(-10 * time.Second).Unix()
	f.entries[0].LastVerifiedAt = since + 5
	w := pollCacheRow(t, newWorkshopCacheTestApp(f), fmt.Sprintf("addon_id=42&cache_entry_id=2&verify_since=%d&server_id=3", since))

	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "Verified")
	assert.Contains(t, body, "verified just now")
	assert.NotContains(t, body, "hx-trigger")
	assert.NotContains(t, body, "Verifying")
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Verified v2-content-address.")
}

func TestHandleWorkshopCache_PollTimesOut(t *testing.T) {
	f := cacheFixture()
	since := time.Now().Add(-10 * time.Minute).Unix()
	w := pollCacheRow(t, newWorkshopCacheTestApp(f), fmt.Sprintf("addon_id=42&cache_entry_id=2&verify_since=%d&server_id=3", since))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "No result yet")
	assert.NotContains(t, w.Body.String(), "hx-trigger")
}

func TestHandleWorkshopCache_PollEntryGoneRemovesRow(t *testing.T) {
	f := cacheFixture()
	w := pollCacheRow(t, newWorkshopCacheTestApp(f), fmt.Sprintf("addon_id=42&cache_entry_id=99&verify_since=%d", time.Now().Unix()))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, strings.TrimSpace(w.Body.String()))
	assert.Contains(t, w.Header().Get("HX-Trigger"), "evicted")
}

func TestHandleWorkshopCache_PollReadErrorToasts(t *testing.T) {
	f := cacheFixture()
	f.entriesErr = errors.New("boom")
	w := pollCacheRow(t, newWorkshopCacheTestApp(f), "addon_id=42&cache_entry_id=2&verify_since=1")
	assert.GreaterOrEqual(t, w.Code, 400)
	assert.Equal(t, "none", w.Header().Get("HX-Reswap"))
}

func TestHandleWorkshopCache_LegacyPageAndBladeRedirectToTab(t *testing.T) {
	app := newWorkshopCacheTestApp(cacheFixture())
	for _, c := range []struct {
		path    string
		handler func(*App, http.ResponseWriter, *http.Request)
		want    string
	}{
		{"/workshop/cache?addon_id=42", (*App).handleWorkshopCache, "/workshop?tab=cache&addon_id=42"},
		{"/workshop/cache", (*App).handleWorkshopCache, "/workshop?tab=cache"},
		{"/workshop/cache-blade?addon_id=42", (*App).handleWorkshopCacheBlade, "/workshop?tab=cache&addon_id=42"},
	} {
		w := httptest.NewRecorder()
		c.handler(app, w, httptest.NewRequest(http.MethodGet, c.path, nil))
		assert.Equal(t, http.StatusSeeOther, w.Code, c.path)
		assert.Equal(t, c.want, w.Header().Get("Location"), c.path)
	}
}

func TestHandleWorkshopCacheEvict_HTMXRemovesRowWithToast(t *testing.T) {
	f := cacheFixture()
	w := postCacheRow(t, newWorkshopCacheTestApp(f), (*App).handleWorkshopCacheEvict, "/workshop/cache/evict", true, cacheRowForm("42", "1"))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, []int64{1}, f.evictCalls)
	assert.Empty(t, strings.TrimSpace(w.Body.String()), "the empty body replaces the row")
	assert.Contains(t, w.Header().Get("HX-Trigger"), `"type":"success"`)
}

func TestHandleWorkshopCacheEvict_PlainPostRedirectsToTab(t *testing.T) {
	f := cacheFixture()
	w := postCacheRow(t, newWorkshopCacheTestApp(f), (*App).handleWorkshopCacheEvict, "/workshop/cache/evict", false, cacheRowForm("42", "1"))
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/workshop?tab=cache&addon_id=42", w.Header().Get("Location"))
}

func TestHandleWorkshopCacheEvict_RPCFailureToastsWithoutSwap(t *testing.T) {
	f := cacheFixture()
	f.evictErr = errors.New("s3 down")
	w := postCacheRow(t, newWorkshopCacheTestApp(f), (*App).handleWorkshopCacheEvict, "/workshop/cache/evict", true, cacheRowForm("42", "1"))
	assert.GreaterOrEqual(t, w.Code, 500)
	assert.Equal(t, "none", w.Header().Get("HX-Reswap"))
	assert.Contains(t, w.Header().Get("HX-Trigger"), "evict this cache entry")
}

func TestHandleWorkshopCacheEvict_BadInput(t *testing.T) {
	app := newWorkshopCacheTestApp(cacheFixture())
	for _, form := range []url.Values{cacheRowForm("abc", "1"), cacheRowForm("42", "abc")} {
		w := postCacheRow(t, app, (*App).handleWorkshopCacheEvict, "/workshop/cache/evict", true, form)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/workshop/cache/evict", nil)
	rec := httptest.NewRecorder()
	app.handleWorkshopCacheEvict(rec, req)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}
