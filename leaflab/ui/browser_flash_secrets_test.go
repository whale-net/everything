package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/browserflash"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	browserFlashSecretsWiFiPassword     = "wifi-password-secret-7f3a9c"
	browserFlashSecretsDeviceCredential = "device-credential-secret-4b2e8d"
)

// The existing-board NVS fixture holds creds/wifi_ssid=OldNet and
// identity/credential plus identity/ar_mark, generated with provision.py.
//
//go:embed testdata/browser_flash_existing_board_nvs.bin
var browserFlashSecretsExistingBoardNVS []byte

type browserFlashSecretsLogCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *browserFlashSecretsLogCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *browserFlashSecretsLogCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

type browserFlashSecretsRequest struct {
	Method   string
	Host     string
	Path     string
	RawQuery string
	Header   http.Header
	Body     string
}

type browserFlashSecretsRequestRecorder struct {
	mu       sync.Mutex
	requests []browserFlashSecretsRequest
}

func (r *browserFlashSecretsRequestRecorder) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body []byte
		if req.Body != nil {
			body, _ = io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(body))
		}
		recorded := browserFlashSecretsRequest{
			Method:   req.Method,
			Host:     req.Host,
			Path:     req.URL.Path,
			RawQuery: req.URL.RawQuery,
			Header:   req.Header.Clone(),
			Body:     string(body),
		}
		r.mu.Lock()
		r.requests = append(r.requests, recorded)
		r.mu.Unlock()
		next.ServeHTTP(w, req)
	})
}

func (r *browserFlashSecretsRequestRecorder) Snapshot() []browserFlashSecretsRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]browserFlashSecretsRequest, len(r.requests))
	copy(out, r.requests)
	return out
}

type browserFlashSecretsHarness struct {
	t         *testing.T
	baseURL   string
	client    *http.Client
	fake      *browserFlashFake
	recorder  *browserFlashSecretsRequestRecorder
	logs      *browserFlashSecretsLogCapture
	enrolCode []string
}

func browserFlashSecretsMux(app *App) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /flash", app.handleBrowserFlashPage)
	mux.HandleFunc("GET /flash/assets/{name}", app.handleBrowserFlashAsset)
	mux.HandleFunc("GET /flash/release", app.handleBrowserFlashRelease)
	mux.HandleFunc("GET /flash/part", app.handleBrowserFlashPart)
	mux.HandleFunc("GET /flash/board", app.handleBrowserFlashBoard)
	mux.HandleFunc("GET /flash/checkin", app.handleBrowserFlashCheckIn)
	mux.HandleFunc("POST /flash/enrolment-code", app.handleBrowserFlashEnrolmentCode)
	return mux
}

func newBrowserFlashSecretsHarness(t *testing.T, fake *browserFlashFake) *browserFlashSecretsHarness {
	t.Helper()
	logCapture := &browserFlashSecretsLogCapture{}
	app := browserFlashTestApp(fake)
	app.logger = slog.New(slog.NewTextHandler(logCapture, &slog.HandlerOptions{Level: slog.LevelDebug}))
	recorder := &browserFlashSecretsRequestRecorder{}
	srv := httptest.NewServer(recorder.Wrap(browserFlashSecretsMux(app)))
	t.Cleanup(srv.Close)
	return &browserFlashSecretsHarness{
		t:        t,
		baseURL:  srv.URL,
		client:   srv.Client(),
		fake:     fake,
		recorder: recorder,
		logs:     logCapture,
	}
}

func (h *browserFlashSecretsHarness) request(ctx context.Context, method, path string) (*http.Response, []byte) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, h.baseURL+path, nil)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		h.t.Fatalf("%s %s: read body: %v", method, path, err)
	}
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("%s %s: status %d: %s", method, path, resp.StatusCode, body)
	}
	return resp, body
}

func (h *browserFlashSecretsHarness) assertPage() {
	h.t.Helper()
	resp, body := h.request(context.Background(), http.MethodGet, "/flash")
	csp := resp.Header.Get("Content-Security-Policy")
	if csp != browserFlashCSP {
		h.t.Errorf("Content-Security-Policy = %q, want %q", csp, browserFlashCSP)
	}
	for _, want := range []string{"script-src 'self' 'wasm-unsafe-eval'", "connect-src 'self'"} {
		if !strings.Contains(csp, want) {
			h.t.Errorf("CSP %q missing %q", csp, want)
		}
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		h.t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}

	scriptSrc := regexp.MustCompile(`<script[^>]*\bsrc="([^"]+)"`)
	scripts := scriptSrc.FindAllStringSubmatch(string(body), -1)
	if len(scripts) == 0 {
		h.t.Fatal("flash page loads no scripts")
	}
	for _, match := range scripts {
		src := match[1]
		if !strings.HasPrefix(src, "/flash/assets/") {
			h.t.Errorf("script src %q is not served by LeafLab from /flash/assets/", src)
		}
		if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//") {
			h.t.Errorf("script src %q is external", src)
		}
		assetResp, assetBody := h.request(context.Background(), http.MethodGet, src)
		if len(assetBody) == 0 {
			h.t.Errorf("script %q is empty", src)
		}
		if got := assetResp.Header.Get("Content-Security-Policy"); got != browserFlashCSP {
			h.t.Errorf("asset %q Content-Security-Policy = %q, want %q", src, got, browserFlashCSP)
		}
	}
	if _, wasm := h.request(context.Background(), http.MethodGet, "/flash/assets/browserflash.wasm"); len(wasm) == 0 {
		h.t.Error("browserflash.wasm is empty")
	}
	for _, match := range regexp.MustCompile(`(?:href|src)="([^"]+)"`).FindAllStringSubmatch(anchorTag.ReplaceAllString(string(body), ""), -1) {
		ref := match[1]
		if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "//") {
			h.t.Errorf("page references external asset %q", ref)
		}
	}
	if strings.Contains(string(body), "cdn.") {
		h.t.Error("page references a CDN")
	}
}

func (h *browserFlashSecretsHarness) fetchRelease(chip, flashSize string) browserflash.ReleasePreview {
	h.t.Helper()
	path := "/flash/release?chip_type=" + url.QueryEscape(chip) + "&flash_size=" + url.QueryEscape(flashSize)
	_, body := h.request(context.Background(), http.MethodGet, path)
	var preview browserflash.ReleasePreview
	if err := json.Unmarshal(body, &preview); err != nil {
		h.t.Fatalf("decode release preview: %v", err)
	}
	return preview
}

// FetchPart implements browserflash.PartFetcher through the real UI handler.
func (h *browserFlashSecretsHarness) FetchPart(ctx context.Context, releaseID int64, partName string) ([]byte, error) {
	path := fmt.Sprintf("/flash/part?release_id=%d&part_name=%s", releaseID, url.QueryEscape(partName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d: %s", path, resp.StatusCode, body)
	}
	return body, nil
}

type browserFlashSecretsBoardResponse struct {
	Known                             bool   `json:"known"`
	Ownership                         string `json:"ownership"`
	DisplayName                       string `json:"display_name"`
	HasCurrentOwnerAndValidCredential bool   `json:"has_current_owner_and_valid_credential"`
}

func browserFlashSecretsOwnership(raw string) browserflash.BoardOwnership {
	value := strings.ToUpper(strings.TrimSpace(raw))
	value = strings.TrimPrefix(value, "BROWSER_FLASH_BOARD_OWNERSHIP_")
	switch value {
	case "NONE":
		return browserflash.OwnershipNone
	case "UNOWNED":
		return browserflash.OwnershipUnowned
	case "CALLER":
		return browserflash.OwnershipCaller
	case "OTHER":
		return browserflash.OwnershipOther
	default:
		return browserflash.OwnershipUnspecified
	}
}

// CheckBoard implements browserflash.BoardChecker through the real UI handler.
func (h *browserFlashSecretsHarness) CheckBoard(ctx context.Context, deviceID string) (browserflash.BoardCheck, error) {
	path := "/flash/board?device_id=" + url.QueryEscape(deviceID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.baseURL+path, nil)
	if err != nil {
		return browserflash.BoardCheck{}, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return browserflash.BoardCheck{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return browserflash.BoardCheck{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return browserflash.BoardCheck{}, fmt.Errorf("GET %s: status %d: %s", path, resp.StatusCode, body)
	}
	var decoded browserFlashSecretsBoardResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return browserflash.BoardCheck{}, err
	}
	return browserflash.BoardCheck{
		Known:                             decoded.Known,
		Ownership:                         browserFlashSecretsOwnership(decoded.Ownership),
		DisplayName:                       decoded.DisplayName,
		HasCurrentOwnerAndValidCredential: decoded.HasCurrentOwnerAndValidCredential,
	}, nil
}

// IssueEnrolmentCode implements browserflash.EnrolmentCodeIssuer through the
// real UI handler, checking the one-time response is not cacheable.
func (h *browserFlashSecretsHarness) IssueEnrolmentCode(ctx context.Context) (browserflash.EnrolmentCode, error) {
	path := "/flash/enrolment-code"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.baseURL+path, nil)
	if err != nil {
		return browserflash.EnrolmentCode{}, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return browserflash.EnrolmentCode{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return browserflash.EnrolmentCode{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return browserflash.EnrolmentCode{}, fmt.Errorf("POST %s: status %d: %s", path, resp.StatusCode, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		h.t.Errorf("POST %s Cache-Control = %q, want no-store", path, got)
	}
	var decoded browserFlashEnrolmentCodeResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return browserflash.EnrolmentCode{}, err
	}
	if strings.TrimSpace(decoded.Code) == "" {
		return browserflash.EnrolmentCode{}, fmt.Errorf("POST %s returned no code", path)
	}
	issued := browserflash.EnrolmentCode{Code: decoded.Code}
	if decoded.ExpiresAt != "" {
		if expires, err := time.Parse(time.RFC3339, decoded.ExpiresAt); err == nil {
			issued.ExpiresAt = expires
		}
	}
	h.enrolCode = append(h.enrolCode, decoded.Code)
	return issued, nil
}

func browserFlashSecretsBoardMemory(nvs, identity []byte) []byte {
	mem := bytes.Repeat([]byte{0xFF}, browserflash.IdentityPartitionOffset+browserflash.IdentityPartitionSize)
	copy(mem[browserflash.NVSPartitionOffset:], nvs)
	copy(mem[browserflash.IdentityPartitionOffset:], identity)
	return mem
}

func browserFlashSecretsReleaseFixture() (*leaflabapipb.GetBrowserFlashReleaseResponse, *leaflabapipb.GetBrowserFlashPartResponse) {
	data := []byte("browser-flash-release-part-payload")
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	names := []string{"bootloader", "partitions", "otadata", "app"}
	offsets := []int64{0x1000, 0x8000, 0xE000, 0x10000}
	parts := make([]*leaflabapipb.BrowserFlashPart, 0, len(names))
	for i, name := range names {
		parts = append(parts, &leaflabapipb.BrowserFlashPart{
			Name:   name,
			Offset: offsets[i],
			Size:   int64(len(data)),
			Sha256: digest,
		})
	}
	return &leaflabapipb.GetBrowserFlashReleaseResponse{
		BuildNumber: 42,
		ReleaseId:   9,
		Parts:       parts,
	}, &leaflabapipb.GetBrowserFlashPartResponse{Data: data}
}

func browserFlashSecretsUniq(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func browserFlashSecretsFlow(t *testing.T, h *browserFlashSecretsHarness, flasher *browserflash.FakeSerialFlasher, mode browserflash.Mode, existing bool, wifiSSID string) []string {
	t.Helper()
	ctx := context.Background()

	rawChip, err := flasher.Chip(ctx)
	if err != nil {
		t.Fatalf("read chip: %v", err)
	}
	chip := browserflash.NormalizeChipType(rawChip)
	rawFlashSize, err := flasher.FlashSize(ctx)
	if err != nil {
		t.Fatalf("read flash size: %v", err)
	}
	flashSize := browserflash.NormalizeFlashSize(rawFlashSize)
	mac, err := flasher.MAC(ctx)
	if err != nil {
		t.Fatalf("read MAC: %v", err)
	}
	deviceID, err := browserflash.DeviceIDFromMACString(mac)
	if err != nil {
		t.Fatalf("device id: %v", err)
	}

	preview := h.fetchRelease(chip, flashSize)
	result := browserflash.PreviewRelease(preview)
	if !result.Ready {
		t.Fatalf("release preview not ready: %+v", result)
	}
	if result.BuildNumber != 42 {
		t.Fatalf("preview build = %d, want 42", result.BuildNumber)
	}
	flashSet, err := browserflash.DownloadFlashSet(ctx, chip, flashSize, preview, h)
	if err != nil {
		t.Fatalf("DownloadFlashSet: %v", err)
	}

	nvs, _, err := browserflash.ReadBoardPartitions(ctx, flasher)
	if err != nil {
		t.Fatalf("read board partitions: %v", err)
	}
	guard, err := browserflash.CheckWriteGuard(ctx, flasher, h, deviceID)
	if err != nil {
		t.Fatalf("CheckWriteGuard: %v", err)
	}
	if !guard.Allowed {
		t.Fatalf("write guard refused: %s", guard.Message)
	}
	if existing && !guard.Board.HasCredential {
		t.Fatal("existing board fixture has no device credential")
	}
	if mode == "" {
		mode = guard.DefaultMode
	}
	if mode == browserflash.ModeNewBoard && guard.Existing {
		t.Fatal("new-board flow ran against an existing board")
	}

	settings, err := browserflash.ProvisioningChanges(guard.Board, mode, browserflash.ProvisioningInput{
		WiFiSSID:     wifiSSID,
		WiFiPassword: browserFlashSecretsWiFiPassword,
	})
	if err != nil {
		t.Fatalf("ProvisioningChanges: %v", err)
	}
	if browserflash.NeedsEnrolmentCode(guard, mode) {
		issued, err := h.IssueEnrolmentCode(ctx)
		if err != nil {
			t.Fatalf("IssueEnrolmentCode: %v", err)
		}
		settings = browserflash.WithEnrolmentCode(settings, issued.Code)
	}

	opts := browserflash.PlanOptions{NVS: nvs, Settings: settings}
	secrets := []string{
		browserFlashSecretsWiFiPassword,
		browserFlashSecretsDeviceCredential,
	}
	if guard.Board.StickerPassword != "" {
		secrets = append(secrets, guard.Board.StickerPassword)
	}
	if mode == browserflash.ModeNewBoard || mode == browserflash.ModeReenrol {
		img, err := browserflash.NewIdentityImage()
		if err != nil {
			t.Fatalf("NewIdentityImage: %v", err)
		}
		opts.Identity = img.Image
		secrets = append(secrets, img.StickerPassword)
	}

	writeResult, err := browserflash.RunGuardedFlash(ctx, flasher, guard, flashSet, opts, mode, true)
	if err != nil {
		t.Fatalf("RunGuardedFlash: %v", err)
	}
	if !writeResult.Verified {
		t.Fatalf("flash not verified: %+v", writeResult)
	}
	if mode == browserflash.ModeNewBoard || mode == browserflash.ModeReenrol {
		if !writeResult.StickerPasswordAvailable || writeResult.StickerPassword == "" {
			t.Fatalf("new identity flash did not return a sticker password: %+v", writeResult)
		}
		secrets = append(secrets, writeResult.StickerPassword)
	}

	since := time.Now().Unix()
	checkinPath := fmt.Sprintf("/flash/checkin?device_id=%s&since=%d&flashed_build=%d", url.QueryEscape(deviceID), since, result.BuildNumber)
	_, checkinBody := h.request(ctx, http.MethodGet, checkinPath)
	var checkin struct {
		State   string `json:"state"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(checkinBody, &checkin); err != nil {
		t.Fatalf("decode check-in response: %v", err)
	}
	if checkin.State != string(browserflash.CheckInConnected) ||
		!strings.Contains(checkin.Message, fmt.Sprintf("connected running build %d", result.BuildNumber)) {
		t.Fatalf("check-in = %+v, want connected running build %d", checkin, result.BuildNumber)
	}
	return browserFlashSecretsUniq(secrets)
}

func browserFlashSecretsRequestText(req browserFlashSecretsRequest) string {
	var b strings.Builder
	b.WriteString(req.Method + " " + req.Host + req.Path)
	if req.RawQuery != "" {
		b.WriteString("?" + req.RawQuery)
	}
	b.WriteByte('\n')
	for key, values := range req.Header {
		b.WriteString(key + ": " + strings.Join(values, ",") + "\n")
	}
	b.WriteString(req.Body)
	return b.String()
}

func browserFlashSecretsFakeRequestText(fake *browserFlashFake) string {
	var b strings.Builder
	for _, r := range fake.releaseReqs {
		fmt.Fprintf(&b, "release %+v\n", r)
	}
	for _, r := range fake.partReqs {
		fmt.Fprintf(&b, "part %+v\n", r)
	}
	for _, r := range fake.boardReqs {
		fmt.Fprintf(&b, "board %+v\n", r)
	}
	for _, r := range fake.checkInReqs {
		fmt.Fprintf(&b, "checkin %+v\n", r)
	}
	for _, r := range fake.enrolmentCodeReqs {
		fmt.Fprintf(&b, "enrolment-code %+v\n", r)
	}
	return b.String()
}

func TestBrowserFlashSecretsStayLocalEndToEnd(t *testing.T) {
	if len(browserFlashSecretsExistingBoardNVS) != browserflash.NVSPartitionSize {
		t.Fatalf("existing board NVS fixture is %d bytes, want %d", len(browserFlashSecretsExistingBoardNVS), browserflash.NVSPartitionSize)
	}

	tests := []struct {
		name          string
		mode          browserflash.Mode
		existing      bool
		wifiSSID      string
		enrolmentCode string
	}{
		{
			name:          "new-board",
			mode:          browserflash.ModeNewBoard,
			existing:      false,
			wifiSSID:      "FreshNet",
			enrolmentCode: "ABCDE-FGHJK",
		},
		{
			name:     "routine",
			mode:     browserflash.ModeRoutine,
			existing: true,
			wifiSSID: "NewNet",
		},
		{
			name:          "reenrol",
			mode:          browserflash.ModeReenrol,
			existing:      true,
			wifiSSID:      "FreshNet",
			enrolmentCode: "KLMNP-QRSTV",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			releaseResp, partResp := browserFlashSecretsReleaseFixture()
			boardResp := &leaflabapipb.CheckBrowserFlashBoardResponse{
				Known:     false,
				Ownership: leaflabapipb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_NONE,
			}
			if tc.existing {
				boardResp = &leaflabapipb.CheckBrowserFlashBoardResponse{
					Known:                             true,
					Ownership:                         leaflabapipb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_CALLER,
					DisplayName:                       "Bench board",
					HasCurrentOwnerAndValidCredential: true,
				}
			}
			var enrolmentResps []*leaflabapipb.CreateEnrolmentCodeResponse
			if tc.enrolmentCode != "" {
				enrolmentResps = append(enrolmentResps, &leaflabapipb.CreateEnrolmentCodeResponse{
					Code:      tc.enrolmentCode,
					ExpiresAt: timestamppb.New(time.Now().Add(15 * time.Minute)),
				})
			}
			fake := &browserFlashFake{
				releaseResp:        releaseResp,
				partResp:           partResp,
				boardResp:          boardResp,
				checkInResp:        &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: true, BuildNumber: 42},
				enrolmentCodeResps: enrolmentResps,
			}
			h := newBrowserFlashSecretsHarness(t, fake)
			h.assertPage()

			var nvs, identity []byte
			if tc.existing {
				nvs = append([]byte(nil), browserFlashSecretsExistingBoardNVS...)
				img, err := browserflash.NewIdentityImage()
				if err != nil {
					t.Fatalf("new existing identity: %v", err)
				}
				identity = img.Image
			} else {
				nvs = bytes.Repeat([]byte{0xFF}, browserflash.NVSPartitionSize)
				identity = bytes.Repeat([]byte{0xFF}, browserflash.IdentityPartitionSize)
			}
			flasher := &browserflash.FakeSerialFlasher{
				ChipValue:      "ESP32",
				FlashSizeValue: "4mb",
				MACValue:       "AA:BB:CC:DD:EE:FF",
				Memory:         browserFlashSecretsBoardMemory(nvs, identity),
			}

			secrets := browserFlashSecretsFlow(t, h, flasher, tc.mode, tc.existing, tc.wifiSSID)

			// Every page-logic endpoint used, and only LeafLab's own flash routes.
			requests := h.recorder.Snapshot()
			paths := map[string]int{}
			for _, req := range requests {
				paths[req.Path]++
				if !strings.HasPrefix(req.Path, "/flash") {
					t.Errorf("page logic requested non-flash path %q", req.Path)
				}
			}
			if paths["/flash"] != 1 {
				t.Errorf("GET /flash requests = %d, want 1", paths["/flash"])
			}
			if paths["/flash/release"] != 1 {
				t.Errorf("GET /flash/release requests = %d, want 1", paths["/flash/release"])
			}
			if paths["/flash/part"] != 4 {
				t.Errorf("GET /flash/part requests = %d, want 4", paths["/flash/part"])
			}
			if paths["/flash/board"] != 1 {
				t.Errorf("GET /flash/board requests = %d, want 1", paths["/flash/board"])
			}
			if paths["/flash/checkin"] != 1 {
				t.Errorf("GET /flash/checkin requests = %d, want 1", paths["/flash/checkin"])
			}
			wantEnrol := 0
			if tc.enrolmentCode != "" {
				wantEnrol = 1
			}
			if paths["/flash/enrolment-code"] != wantEnrol {
				t.Errorf("POST /flash/enrolment-code requests = %d, want %d", paths["/flash/enrolment-code"], wantEnrol)
			}
			if len(h.enrolCode) != wantEnrol {
				t.Errorf("enrolment codes received = %d, want %d", len(h.enrolCode), wantEnrol)
			}
			if len(fake.enrolmentCodeReqs) != wantEnrol {
				t.Errorf("CreateEnrolmentCode API calls = %d, want %d", len(fake.enrolmentCodeReqs), wantEnrol)
			}

			// No Wi-Fi password, sticker password or device credential in any
			// request the page logic makes (HTTP to LeafLab or API calls).
			var requestTexts []string
			for _, req := range requests {
				requestTexts = append(requestTexts, browserFlashSecretsRequestText(req))
			}
			requestTexts = append(requestTexts, browserFlashSecretsFakeRequestText(fake))
			for _, secret := range secrets {
				for _, text := range requestTexts {
					if strings.Contains(text, secret) {
						t.Errorf("secret %q appeared in a request: %s", secret, text)
					}
				}
			}

			// None of those secrets nor the enrolment code appears in server logs.
			logText := h.logs.String()
			logSecrets := append([]string(nil), secrets...)
			logSecrets = append(logSecrets, h.enrolCode...)
			for _, secret := range browserFlashSecretsUniq(logSecrets) {
				if strings.Contains(logText, secret) {
					t.Errorf("secret %q appeared in server logs: %s", secret, logText)
				}
			}
		})
	}
}
