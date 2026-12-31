package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/whale-net/everything/leaflab/browserflash"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type browserFlashFake struct {
	*fakeLeafLabAPIClient

	releaseResp *leaflabapipb.GetBrowserFlashReleaseResponse
	releaseErr  error
	releaseReqs []*leaflabapipb.GetBrowserFlashReleaseRequest

	partResp *leaflabapipb.GetBrowserFlashPartResponse
	partErr  error
	partReqs []*leaflabapipb.GetBrowserFlashPartRequest

	boardResp *leaflabapipb.CheckBrowserFlashBoardResponse
	boardErr  error
	boardReqs []*leaflabapipb.CheckBrowserFlashBoardRequest

	checkInResp *leaflabapipb.GetBrowserFlashCheckInResponse
	checkInErr  error
	checkInReqs []*leaflabapipb.GetBrowserFlashCheckInRequest

	enrolmentCodeResps []*leaflabapipb.CreateEnrolmentCodeResponse
	enrolmentCodeErr   error
	enrolmentCodeReqs  []*leaflabapipb.CreateEnrolmentCodeRequest
}

var anchorTag = regexp.MustCompile(`<a\s[^>]*>`)

func (f *browserFlashFake) GetBrowserFlashRelease(_ context.Context, in *leaflabapipb.GetBrowserFlashReleaseRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBrowserFlashReleaseResponse, error) {
	f.releaseReqs = append(f.releaseReqs, in)
	if f.releaseErr != nil {
		return nil, f.releaseErr
	}
	return f.releaseResp, nil
}

func (f *browserFlashFake) GetBrowserFlashPart(_ context.Context, in *leaflabapipb.GetBrowserFlashPartRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBrowserFlashPartResponse, error) {
	f.partReqs = append(f.partReqs, in)
	if f.partErr != nil {
		return nil, f.partErr
	}
	return f.partResp, nil
}

func (f *browserFlashFake) CheckBrowserFlashBoard(_ context.Context, in *leaflabapipb.CheckBrowserFlashBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.CheckBrowserFlashBoardResponse, error) {
	f.boardReqs = append(f.boardReqs, in)
	if f.boardErr != nil {
		return nil, f.boardErr
	}
	return f.boardResp, nil
}

func (f *browserFlashFake) GetBrowserFlashCheckIn(_ context.Context, in *leaflabapipb.GetBrowserFlashCheckInRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBrowserFlashCheckInResponse, error) {
	f.checkInReqs = append(f.checkInReqs, in)
	if f.checkInErr != nil {
		return nil, f.checkInErr
	}
	return f.checkInResp, nil
}

func (f *browserFlashFake) CreateEnrolmentCode(_ context.Context, in *leaflabapipb.CreateEnrolmentCodeRequest, _ ...grpc.CallOption) (*leaflabapipb.CreateEnrolmentCodeResponse, error) {
	f.enrolmentCodeReqs = append(f.enrolmentCodeReqs, in)
	if f.enrolmentCodeErr != nil {
		return nil, f.enrolmentCodeErr
	}
	idx := len(f.enrolmentCodeReqs) - 1
	if idx >= len(f.enrolmentCodeResps) {
		return nil, status.Error(codes.Internal, "no enrolment code fixture")
	}
	return f.enrolmentCodeResps[idx], nil
}

func browserFlashTestApp(fake *browserFlashFake) *App {
	return &App{api: &LeafLabClient{api: fake}}
}

func getBrowserFlashPage(t *testing.T, app *App) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	app.handleBrowserFlashPage(rec, httptest.NewRequest(http.MethodGet, "/flash", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", rec.Code, rec.Body.String())
	}
	return rec
}

func TestBrowserFlashPage_CSPAndSelfHostedScriptsOnly(t *testing.T) {
	rec := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{}))

	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"script-src 'self' 'wasm-unsafe-eval'", "connect-src 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q missing %q", csp, want)
		}
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", rec.Header().Get("X-Content-Type-Options"))
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}

	body := rec.Body.String()
	scriptSrc := regexp.MustCompile(`<script[^>]*\bsrc="([^"]+)"`)
	matches := scriptSrc.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		t.Fatal("page loads no scripts")
	}
	for _, m := range matches {
		src := m[1]
		if !strings.HasPrefix(src, "/flash/assets/") {
			t.Errorf("script src %q is not served by LeafLab from /flash/assets/", src)
		}
		if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//") {
			t.Errorf("script src %q is external", src)
		}
	}
	// Every loaded asset URL must be same-origin; plain <a> links load nothing.
	assets := anchorTag.ReplaceAllString(body, "")
	hrefSrc := regexp.MustCompile(`(?:href|src)="([^"]+)"`)
	for _, m := range hrefSrc.FindAllStringSubmatch(assets, -1) {
		v := m[1]
		if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "//") {
			t.Errorf("page references external asset %q", v)
		}
	}
	if strings.Contains(body, "cdn.") {
		t.Errorf("page still references a CDN")
	}
}

func TestBrowserFlashPage_ShowsProvisioningFields(t *testing.T) {
	body := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String()
	for _, id := range []string{
		"browser-flash-provisioning",
		"browser-flash-wifi-ssid",
		"browser-flash-wifi-password",
		"browser-flash-api-host",
		"browser-flash-clear-api-host",
		"browser-flash-mqtt-host",
		"browser-flash-clear-mqtt-host",
		"browser-flash-mqtt-port",
		"browser-flash-clear-mqtt-port",
		"browser-flash-mqtt-tls",
		"browser-flash-clear-mqtt-tls",
		"browser-flash-dev-ota",
		"browser-flash-clear-dev-ota",
	} {
		if !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("flash page is missing input %q", id)
		}
	}
	if strings.Contains(body, "<form") {
		t.Errorf("flash page must not wrap provisioning inputs in a form post")
	}
}

func TestBrowserFlashAdapter_SendsProvisioningOnlyToWasmWrite(t *testing.T) {
	js := string(browserFlashAdapterJS)
	uses := 0
	for _, line := range strings.Split(js, "\n") {
		if strings.Contains(line, "provisioningPayload()") && !strings.Contains(line, "function provisioningPayload()") {
			uses++
			if !strings.Contains(line, `callFlash("write",`) {
				t.Errorf("provisioningPayload used outside the wasm write call: %s", strings.TrimSpace(line))
			}
		}
	}
	if uses != 1 {
		t.Errorf("provisioningPayload used %d times, want only the wasm write call", uses)
	}
	for _, line := range strings.Split(js, "\n") {
		if strings.Contains(line, "fetch(") &&
			!strings.Contains(line, "/flash/assets/browserflash.wasm") &&
			!strings.Contains(line, "/flash/checkin") {
			t.Errorf("adapter issues a network request: %s", strings.TrimSpace(line))
		}
	}
	for _, forbidden := range []string{"XMLHttpRequest", "sendBeacon", "FormData", "URLSearchParams"} {
		if strings.Contains(js, forbidden) {
			t.Errorf("adapter uses %s", forbidden)
		}
	}
	for _, want := range []string{"/flash/checkin", "flashed_build=", "since="} {
		if !strings.Contains(js, want) {
			t.Errorf("adapter never polls check-in: missing %q", want)
		}
	}
}

// The adapter has no JS test runner, so pin the two serial calls esptool-js
// gets wrong silently: the image type and the restart after writing.
func TestBrowserFlashAdapter_WritesBinaryStringsAndRestartsBoard(t *testing.T) {
	js := string(browserFlashAdapterJS)
	for _, want := range []string{"data: loader.ui8ToBstr(bytes)", "await SerialFlasher.release()", "setRTS(true)"} {
		if !strings.Contains(js, want) {
			t.Errorf("adapter missing %q", want)
		}
	}
}

func TestBrowserFlashPage_ShowsSupportGuidanceAndPortRemedies(t *testing.T) {
	body := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String()
	if !strings.Contains(body, browserflash.SupportedBrowserGuidance) {
		t.Errorf("page does not show browser support guidance before any input")
	}
	for _, remedy := range browserflash.PortRemedies() {
		if !strings.Contains(body, remedy.Title) {
			t.Errorf("page missing port remedy %q", remedy.Title)
		}
	}
	if !strings.Contains(body, "browser-flash-unsupported") {
		t.Errorf("page has no unsupported-browser panel")
	}
}

func TestBrowserFlashAssets_ServedLocallyWithCSP(t *testing.T) {
	app := browserFlashTestApp(&browserFlashFake{})
	for name := range browserFlashAssets {
		req := httptest.NewRequest(http.MethodGet, "/flash/assets/"+name, nil)
		req.SetPathValue("name", name)
		rec := httptest.NewRecorder()
		app.handleBrowserFlashAsset(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", name, rec.Code)
			continue
		}
		if rec.Body.Len() == 0 {
			t.Errorf("%s: empty asset", name)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: missing CSP header", name)
		}
		if got, want := rec.Header().Get("Content-Type"), browserFlashAssets[name].contentType; got != want {
			t.Errorf("%s: Content-Type = %q, want %q", name, got, want)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/flash/assets/missing.js", nil)
	req.SetPathValue("name", "missing.js")
	rec := httptest.NewRecorder()
	app.handleBrowserFlashAsset(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown asset: status = %d, want 404", rec.Code)
	}
}

func browserFlashMuxWithOIDC(t *testing.T) *http.ServeMux {
	t.Helper()
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 issuer.URL,
			"authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint":         issuer.URL + "/token",
			"jwks_uri":               issuer.URL + "/jwks",
		})
	}))
	t.Cleanup(issuer.Close)
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:             htmxauth.AuthModeOIDC,
		SessionSecret:    "test-secret",
		SessionName:      "leaflab-ui-browserflash-test",
		OIDCIssuer:       issuer.URL,
		OIDCClientID:     "ui",
		OIDCClientSecret: "secret",
		OIDCRedirectURL:  "http://ui.test/auth/callback",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	app := &App{
		config: &Config{AuthMode: "oidc"},
		auth:   authn,
		api:    &LeafLabClient{api: &browserFlashFake{}},
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return mux
}

func TestBrowserFlashRoutes_UnauthenticatedRefused(t *testing.T) {
	mux := browserFlashMuxWithOIDC(t)
	for _, path := range []string{
		"/flash",
		"/flash/assets/browser_flash.js",
		"/flash/release?chip_type=esp32&flash_size=4MB",
		"/flash/part?release_id=1&part_name=app",
		"/flash/board?device_id=leaflab-001122334455",
		"/flash/checkin?device_id=leaflab-001122334455",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Errorf("%s: status = %d, want 303 to sign-in", path, rec.Code)
			continue
		}
		loc := rec.Header().Get("Location")
		if !strings.HasPrefix(loc, "/auth/login") {
			t.Errorf("%s: Location = %q, want /auth/login", path, loc)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/flash/enrolment-code", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("POST /flash/enrolment-code: status = %d, want 303 to sign-in", rec.Code)
	} else if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/auth/login") {
		t.Errorf("POST /flash/enrolment-code: Location = %q, want /auth/login", loc)
	}
}

func TestBrowserFlashEnrolmentCode_IssuesFreshNoStoreAndNeverLogsSecrets(t *testing.T) {
	expires := []time.Time{
		time.Date(2026, 3, 1, 12, 15, 0, 0, time.UTC),
		time.Date(2026, 3, 1, 12, 20, 0, 0, time.UTC),
	}
	fake := &browserFlashFake{enrolmentCodeResps: []*leaflabapipb.CreateEnrolmentCodeResponse{
		{Code: "ENROL-FIRST-123", ExpiresAt: timestamppb.New(expires[0])},
		{Code: "ENROL-SECOND-456", ExpiresAt: timestamppb.New(expires[1])},
	}}
	app := browserFlashTestApp(fake)
	var logs strings.Builder
	app.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	wantCodes := []string{"ENROL-FIRST-123", "ENROL-SECOND-456"}
	for i := range wantCodes {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost,
			"/flash/enrolment-code?wifi_ssid=LeakNet&wifi_password=leak-pass-123",
			strings.NewReader(`{"wifi_ssid":"LeakNet","wifi_password":"leak-pass-123"}`))
		app.handleBrowserFlashEnrolmentCode(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d: status = %d; body: %s", i, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("call %d: Cache-Control = %q, want no-store", i, got)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("call %d: missing CSP header", i)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("call %d: Content-Type = %q, want application/json", i, ct)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("call %d: decode response: %v", i, err)
		}
		if body["code"] != wantCodes[i] {
			t.Errorf("call %d: code = %q, want fresh %q", i, body["code"], wantCodes[i])
		}
		if body["expires_at"] != expires[i].Format(time.RFC3339) {
			t.Errorf("call %d: expires_at = %q, want %q", i, body["expires_at"], expires[i].Format(time.RFC3339))
		}
		if strings.Contains(rec.Body.String(), "leak-pass-123") || strings.Contains(rec.Body.String(), "LeakNet") {
			t.Errorf("call %d: response echoed submitted Wi-Fi values: %s", i, rec.Body.String())
		}
	}
	if len(fake.enrolmentCodeReqs) != 2 {
		t.Fatalf("CreateEnrolmentCode calls = %d, want 2 (fresh code per write)", len(fake.enrolmentCodeReqs))
	}

	logged := logs.String()
	for _, secret := range []string{"ENROL-FIRST-123", "ENROL-SECOND-456", "LeakNet", "leak-pass-123"} {
		if strings.Contains(logged, secret) {
			t.Errorf("server log leaked %q: %s", secret, logged)
		}
	}
}

func TestBrowserFlashEnrolmentCode_ErrorsNeverLeakSecrets(t *testing.T) {
	t.Run("upstream error returns 502 no-store without logging secrets", func(t *testing.T) {
		fake := &browserFlashFake{enrolmentCodeErr: status.Error(codes.PermissionDenied, "not allowed")}
		app := browserFlashTestApp(fake)
		var logs strings.Builder
		app.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		rec := httptest.NewRecorder()
		app.handleBrowserFlashEnrolmentCode(rec, httptest.NewRequest(http.MethodPost, "/flash/enrolment-code?wifi_password=leak-pass-123", nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		logged := logs.String()
		for _, secret := range []string{"ENROL-", "leak-pass-123"} {
			if strings.Contains(logged, secret) {
				t.Errorf("server log leaked %q: %s", secret, logged)
			}
		}
	})

	t.Run("unauthenticated redirects to sign-in", func(t *testing.T) {
		fake := &browserFlashFake{enrolmentCodeErr: status.Error(codes.Unauthenticated, "token revoked")}
		app := browserFlashTestApp(fake)
		rec := httptest.NewRecorder()
		app.handleBrowserFlashEnrolmentCode(rec, httptest.NewRequest(http.MethodPost, "/flash/enrolment-code", nil))
		if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/auth/login") {
			t.Errorf("status %d, Location %q; want 303 to /auth/login", rec.Code, rec.Header().Get("Location"))
		}
	})
}

func TestBrowserFlashRelease_ProxiesPreviewAndRefusals(t *testing.T) {
	fake := &browserFlashFake{releaseResp: &leaflabapipb.GetBrowserFlashReleaseResponse{
		BuildNumber: 42,
		ReleaseId:   9,
		Parts: []*leaflabapipb.BrowserFlashPart{
			{Name: "app", Offset: 0x10000, Size: 123, Sha256: "abc"},
		},
	}}
	app := browserFlashTestApp(fake)
	req := httptest.NewRequest(http.MethodGet, "/flash/release?chip_type=esp32&flash_size=4MB", nil)
	rec := httptest.NewRecorder()
	app.handleBrowserFlashRelease(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("release response missing CSP header")
	}
	if len(fake.releaseReqs) != 1 || fake.releaseReqs[0].GetChipType() != "esp32" || fake.releaseReqs[0].GetFlashSize() != "4MB" {
		t.Errorf("GetBrowserFlashRelease requests = %+v, want chip esp32 flash 4MB", fake.releaseReqs)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["build_number"].(float64) != 42 || body["release_id"].(float64) != 9 {
		t.Errorf("body = %v, want build 42 release 9", body)
	}
	if body["refusal_reason"] != "" {
		t.Errorf("refusal_reason = %v, want empty", body["refusal_reason"])
	}
	parts := body["parts"].([]any)
	if len(parts) != 1 {
		t.Fatalf("parts = %v, want one", parts)
	}
	part := parts[0].(map[string]any)
	if part["name"] != "app" || part["sha256"] != "abc" || part["offset"].(float64) != 0x10000 || part["size"].(float64) != 123 {
		t.Errorf("part = %v", part)
	}

	for _, tc := range []struct {
		refusal leaflabapipb.BrowserFlashReleaseRefusal
		want    string
	}{
		{leaflabapipb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_NO_COMPLETE_RELEASE, string(browserflash.RefusalNoCompleteRelease)},
		{leaflabapipb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_INCOMPATIBLE_CHIP, string(browserflash.RefusalIncompatibleChip)},
	} {
		fake.releaseResp = &leaflabapipb.GetBrowserFlashReleaseResponse{RefusalReason: tc.refusal}
		rec := httptest.NewRecorder()
		app.handleBrowserFlashRelease(rec, httptest.NewRequest(http.MethodGet, "/flash/release", nil))
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode refusal: %v", err)
		}
		if body["refusal_reason"] != tc.want {
			t.Errorf("refusal %v mapped to %v, want %q", tc.refusal, body["refusal_reason"], tc.want)
		}
	}

	fake.releaseResp = nil
	fake.releaseErr = status.Error(codes.Unauthenticated, "token revoked")
	rec = httptest.NewRecorder()
	app.handleBrowserFlashRelease(rec, httptest.NewRequest(http.MethodGet, "/flash/release", nil))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/auth/login") {
		t.Errorf("unauthenticated release: status %d, Location %q; want redirect to sign-in", rec.Code, rec.Header().Get("Location"))
	}
}

func TestBrowserFlashPart_ValidatesAndProxiesBytes(t *testing.T) {
	fake := &browserFlashFake{partResp: &leaflabapipb.GetBrowserFlashPartResponse{Data: []byte{1, 2, 3}}}
	app := browserFlashTestApp(fake)

	for _, tc := range []string{
		"/flash/part?part_name=app",
		"/flash/part?release_id=0&part_name=app",
		"/flash/part?release_id=abc&part_name=app",
		"/flash/part?release_id=9",
	} {
		rec := httptest.NewRecorder()
		app.handleBrowserFlashPart(rec, httptest.NewRequest(http.MethodGet, tc, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", tc, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	app.handleBrowserFlashPart(rec, httptest.NewRequest(http.MethodGet, "/flash/part?release_id=9&part_name=app", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != string([]byte{1, 2, 3}) {
		t.Errorf("body = %v, want [1 2 3]", rec.Body.Bytes())
	}
	if rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", rec.Header().Get("Content-Type"))
	}
	if len(fake.partReqs) != 1 || fake.partReqs[0].GetReleaseId() != 9 || fake.partReqs[0].GetPartName() != "app" {
		t.Errorf("GetBrowserFlashPart requests = %+v, want release 9 part app", fake.partReqs)
	}
}

func TestBrowserFlashCheckIn_ReturnWatchStates(t *testing.T) {
	ingest := func(t *testing.T, fake *browserFlashFake, flashedBuild, elapsedSeconds int64) map[string]any {
		t.Helper()
		app := browserFlashTestApp(fake)
		since := time.Now().Add(-time.Duration(elapsedSeconds) * time.Second).Unix()
		rec := httptest.NewRecorder()
		url := fmt.Sprintf("/flash/checkin?device_id=leaflab-001122334455&since=%d&flashed_build=%d", since, flashedBuild)
		app.handleBrowserFlashCheckIn(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body: %s", rec.Code, rec.Body.String())
		}
		if len(fake.checkInReqs) != 1 {
			t.Fatalf("GetBrowserFlashCheckIn calls = %d, want 1", len(fake.checkInReqs))
		}
		if fake.checkInReqs[0].GetDeviceId() != "leaflab-001122334455" || fake.checkInReqs[0].GetSince().GetSeconds() != since {
			t.Errorf("GetBrowserFlashCheckIn request = %+v, want device id and since %d", fake.checkInReqs[0], since)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return body
	}

	t.Run("connected running the flashed build", func(t *testing.T) {
		fake := &browserFlashFake{checkInResp: &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: true, BuildNumber: 42}}
		body := ingest(t, fake, 42, 10)
		if body["state"] != "connected" {
			t.Errorf("state = %v, want connected", body["state"])
		}
		message, _ := body["message"].(string)
		if !strings.Contains(message, "connected running build 42") {
			t.Errorf("message = %q, want connected running build 42", message)
		}
		if steps, ok := body["next_steps"].([]any); !ok || len(steps) != 0 {
			t.Errorf("next_steps = %v, want empty", body["next_steps"])
		}
	})

	t.Run("different build is not reported as connected", func(t *testing.T) {
		fake := &browserFlashFake{checkInResp: &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: true, BuildNumber: 41}}
		body := ingest(t, fake, 42, 10)
		if body["state"] != "different_build" {
			t.Errorf("state = %v, want different_build", body["state"])
		}
		message, _ := body["message"].(string)
		if strings.Contains(message, "connected running build 42") || !strings.Contains(message, "41") || !strings.Contains(message, "42") {
			t.Errorf("message = %q, want reported build 41 and flashed build 42, not success", message)
		}
	})

	t.Run("no check-in after five minutes times out with next steps", func(t *testing.T) {
		fake := &browserFlashFake{checkInResp: &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: false}}
		body := ingest(t, fake, 42, 6*60)
		if body["state"] != "timeout" {
			t.Errorf("state = %v, want timeout", body["state"])
		}
		message, _ := body["message"].(string)
		if !strings.Contains(message, "5 minutes") {
			t.Errorf("message = %q, want the 5 minute timeout", message)
		}
		steps, ok := body["next_steps"].([]any)
		if !ok || len(steps) == 0 {
			t.Fatalf("next_steps = %v, want next steps", body["next_steps"])
		}
		var joined []string
		for _, step := range steps {
			s, _ := step.(string)
			joined = append(joined, s)
		}
		text := strings.Join(joined, " ")
		if !strings.Contains(text, "routine re-flash") || !strings.Contains(strings.ToLower(text), "not re-enrol") {
			t.Errorf("next steps = %v, want a routine re-flash that is not re-enrol", joined)
		}
		if !strings.Contains(text, "hotspot portal") {
			t.Errorf("next steps = %v, want the board's hotspot portal", joined)
		}
	})

	t.Run("reported different build after five minutes times out with next steps", func(t *testing.T) {
		fake := &browserFlashFake{checkInResp: &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: true, BuildNumber: 41}}
		body := ingest(t, fake, 42, 6*60)
		if body["state"] != "timeout" {
			t.Errorf("state = %v, want timeout", body["state"])
		}
		message, _ := body["message"].(string)
		if !strings.Contains(message, "5 minutes") || !strings.Contains(message, "41") {
			t.Errorf("message = %q, want timeout naming reported build 41", message)
		}
		steps, ok := body["next_steps"].([]any)
		if !ok || len(steps) == 0 {
			t.Errorf("next_steps = %v, want next steps", body["next_steps"])
		}
	})

	t.Run("plain check-in without flashed_build keeps existing payload", func(t *testing.T) {
		fake := &browserFlashFake{checkInResp: &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: true, BuildNumber: 42}}
		app := browserFlashTestApp(fake)
		rec := httptest.NewRecorder()
		app.handleBrowserFlashCheckIn(rec, httptest.NewRequest(http.MethodGet, "/flash/checkin?device_id=leaflab-001122334455&since=10", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if _, ok := body["state"]; ok {
			t.Errorf("state = %v, want no state without flashed_build", body["state"])
		}
		if _, ok := body["next_steps"]; ok {
			t.Errorf("next_steps = %v, want none without flashed_build", body["next_steps"])
		}
	})

	t.Run("validates flashed_build and since", func(t *testing.T) {
		app := browserFlashTestApp(&browserFlashFake{})
		for _, tc := range []string{
			"/flash/checkin?device_id=x&since=10&flashed_build=nope",
			"/flash/checkin?device_id=x&since=10&flashed_build=0",
			"/flash/checkin?device_id=x&flashed_build=42",
		} {
			rec := httptest.NewRecorder()
			app.handleBrowserFlashCheckIn(rec, httptest.NewRequest(http.MethodGet, tc, nil))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s: status = %d, want 400", tc, rec.Code)
			}
		}
	})

	if body := getBrowserFlashPage(t, browserFlashTestApp(&browserFlashFake{})).Body.String(); !strings.Contains(body, `id="browser-flash-return"`) {
		t.Error("flash page has no return-watch panel")
	}
}

func TestBrowserFlashBoardAndCheckIn_ProxyJSON(t *testing.T) {
	reportedAt := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	fake := &browserFlashFake{
		boardResp: &leaflabapipb.CheckBrowserFlashBoardResponse{
			Known:      true,
			Ownership:  leaflabapipb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_CALLER,
			DisplayName: "Bench board",
		},
		checkInResp: &leaflabapipb.GetBrowserFlashCheckInResponse{
			Reported:    true,
			BuildNumber: 42,
			ReportedAt:  timestamppb.New(reportedAt),
		},
	}
	app := browserFlashTestApp(fake)

	rec := httptest.NewRecorder()
	app.handleBrowserFlashBoard(rec, httptest.NewRequest(http.MethodGet, "/flash/board?device_id=leaflab-001122334455", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("board status = %d; body: %s", rec.Code, rec.Body.String())
	}
	var board map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &board); err != nil {
		t.Fatalf("decode board: %v", err)
	}
	if board["known"] != true || board["display_name"] != "Bench board" || board["ownership"] != "BROWSER_FLASH_BOARD_OWNERSHIP_CALLER" {
		t.Errorf("board body = %v", board)
	}
	if len(fake.boardReqs) != 1 || fake.boardReqs[0].GetDeviceId() != "leaflab-001122334455" {
		t.Errorf("CheckBrowserFlashBoard requests = %+v", fake.boardReqs)
	}

	rec = httptest.NewRecorder()
	app.handleBrowserFlashBoard(rec, httptest.NewRequest(http.MethodGet, "/flash/board", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing device_id: status = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	app.handleBrowserFlashCheckIn(rec, httptest.NewRequest(http.MethodGet, "/flash/checkin?device_id=leaflab-001122334455&since=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("checkin status = %d; body: %s", rec.Code, rec.Body.String())
	}
	var checkIn map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &checkIn); err != nil {
		t.Fatalf("decode checkin: %v", err)
	}
	if checkIn["reported"] != true || checkIn["build_number"].(float64) != 42 || checkIn["reported_at"] != "2026-03-01T12:00:00Z" {
		t.Errorf("checkin body = %v", checkIn)
	}
	if len(fake.checkInReqs) != 1 || fake.checkInReqs[0].GetSince().GetSeconds() != 10 {
		t.Errorf("GetBrowserFlashCheckIn requests = %+v, want since 10", fake.checkInReqs)
	}

	rec = httptest.NewRecorder()
	app.handleBrowserFlashCheckIn(rec, httptest.NewRequest(http.MethodGet, "/flash/checkin?device_id=x&since=nope", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid since: status = %d, want 400", rec.Code)
	}
}
