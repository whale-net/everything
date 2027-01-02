package main

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/browserflash"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// browserFlashCSP locks the flash page to LeafLab's own origin: no script
// may come from another host and the wasm module may be instantiated.
const browserFlashCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; connect-src 'self'; style-src 'self'; img-src 'self' data:"

//go:embed assets/wasm_exec.js
var browserFlashWasmExecJS []byte

//go:embed assets/esptool-js.bundle.js
var browserFlashEsptoolJS []byte

//go:embed assets/browser_flash.js
var browserFlashAdapterJS []byte

//go:embed assets/daisyui.css
var browserFlashDaisyUICSS []byte

//go:embed assets/browserflash.wasm
var browserFlashWasm []byte

func setBrowserFlashHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", browserFlashCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// handleBrowserFlashPage renders the standalone flash page (GET /flash).
func (app *App) handleBrowserFlashPage(w http.ResponseWriter, r *http.Request) {
	setBrowserFlashHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	remedies := browserflash.PortRemedies()
	data := pages.BrowserFlashPageData{
		Title:                 "Flash a board · LeafLab",
		SupportMessage:        browserflash.BrowserSupport(false).Message,
		OwnedByOtherMessage:   browserflash.OwnedByOtherMessage,
		CannotTellMessage:     browserflash.CannotTellMessage,
		StickerPasswordPrompt: browserflash.StickerPasswordPrompt,
		FailureMessage:        browserflash.FailureMessage,
		ShowSetupHelp:         app.setupHelpOffered(),
		RoutineKept:           browserflash.RoutineKeptItems(),
		RoutineReplaced:       browserflash.RoutineReplacedItems(),
		ReenrolDestroyed:      browserflash.ReenrolDestroyedItems(),
		Remedies:              make([]pages.BrowserFlashRemedy, 0, len(remedies)),
	}
	for _, remedy := range remedies {
		links := make([]pages.BrowserFlashLink, 0, len(remedy.Links))
		for _, link := range remedy.Links {
			links = append(links, pages.BrowserFlashLink{Label: link.Label, URL: link.URL})
		}
		data.Remedies = append(data.Remedies, pages.BrowserFlashRemedy{
			Title: remedy.Title,
			Text:  remedy.Text,
			Links: links,
		})
	}
	if user := htmxauth.GetUser(r.Context()); user != nil {
		data.Username = user.PreferredUsername
		if data.Username == "" {
			data.Username = user.Name
		}
	}
	if err := pages.BrowserFlashPage(data).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render browser flash page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

type browserFlashAsset struct {
	contentType string
	data        []byte
}

var browserFlashAssets = map[string]browserFlashAsset{
	"wasm_exec.js":         {contentType: "text/javascript; charset=utf-8", data: browserFlashWasmExecJS},
	"esptool-js.bundle.js": {contentType: "text/javascript; charset=utf-8", data: browserFlashEsptoolJS},
	"browser_flash.js":     {contentType: "text/javascript; charset=utf-8", data: browserFlashAdapterJS},
	"daisyui.css":          {contentType: "text/css; charset=utf-8", data: browserFlashDaisyUICSS},
	"browserflash.wasm":    {contentType: "application/wasm", data: browserFlashWasm},
}

// handleBrowserFlashAsset serves the page's own scripts and styles
// (GET /flash/assets/{name}); nothing is loaded from a public CDN.
func (app *App) handleBrowserFlashAsset(w http.ResponseWriter, r *http.Request) {
	setBrowserFlashHeaders(w)
	asset, ok := browserFlashAssets[r.PathValue("name")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", asset.contentType)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(asset.data)
}

type browserFlashPartJSON struct {
	Name   string `json:"name"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// handleBrowserFlashRelease proxies GetBrowserFlashRelease for the
// connected board's chip and flash size (GET /flash/release).
func (app *App) handleBrowserFlashRelease(w http.ResponseWriter, r *http.Request) {
	setBrowserFlashHeaders(w)
	q := r.URL.Query()
	resp, err := app.api.GetBrowserFlashRelease(r.Context(), q.Get("chip_type"), q.Get("flash_size"))
	if err != nil {
		app.writeBrowserFlashAPIError(w, r, err)
		return
	}
	parts := make([]browserFlashPartJSON, 0, len(resp.GetParts()))
	for _, p := range resp.GetParts() {
		parts = append(parts, browserFlashPartJSON{
			Name:   p.GetName(),
			Offset: p.GetOffset(),
			Size:   p.GetSize(),
			SHA256: p.GetSha256(),
		})
	}
	writeBrowserFlashJSON(w, map[string]any{
		"build_number":   resp.GetBuildNumber(),
		"release_id":     resp.GetReleaseId(),
		"parts":          parts,
		"refusal_reason": browserFlashRefusalReason(resp.GetRefusalReason()),
	})
}

// handleBrowserFlashPart proxies one flash part's bytes
// (GET /flash/part?release_id=&part_name=).
func (app *App) handleBrowserFlashPart(w http.ResponseWriter, r *http.Request) {
	setBrowserFlashHeaders(w)
	q := r.URL.Query()
	releaseID, err := strconv.ParseInt(q.Get("release_id"), 10, 64)
	if err != nil || releaseID <= 0 {
		http.Error(w, "invalid release_id", http.StatusBadRequest)
		return
	}
	partName := q.Get("part_name")
	if partName == "" {
		http.Error(w, "missing part_name", http.StatusBadRequest)
		return
	}
	resp, err := app.api.GetBrowserFlashPart(r.Context(), releaseID, partName)
	if err != nil {
		app.writeBrowserFlashAPIError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(resp.GetData())
}

// handleBrowserFlashBoard proxies CheckBrowserFlashBoard for a device id
// (GET /flash/board?device_id=).
func (app *App) handleBrowserFlashBoard(w http.ResponseWriter, r *http.Request) {
	setBrowserFlashHeaders(w)
	deviceID := r.URL.Query().Get("device_id")
	if deviceID == "" {
		http.Error(w, "missing device_id", http.StatusBadRequest)
		return
	}
	resp, err := app.api.CheckBrowserFlashBoard(r.Context(), deviceID)
	if err != nil {
		app.writeBrowserFlashAPIError(w, r, err)
		return
	}
	writeBrowserFlashJSON(w, map[string]any{
		"known":                                  resp.GetKnown(),
		"ownership":                              resp.GetOwnership().String(),
		"display_name":                           resp.GetDisplayName(),
		"has_current_owner_and_valid_credential": resp.GetHasCurrentOwnerAndValidCredential(),
	})
}

// handleBrowserFlashCheckIn proxies GetBrowserFlashCheckIn for a device id
// (GET /flash/checkin?device_id=&since=&flashed_build=). After a verified
// write, since is the write completion time; with flashed_build present the
// response also says whether the board came back on that build or timed out.
func (app *App) handleBrowserFlashCheckIn(w http.ResponseWriter, r *http.Request) {
	setBrowserFlashHeaders(w)
	q := r.URL.Query()
	deviceID := q.Get("device_id")
	if deviceID == "" {
		http.Error(w, "missing device_id", http.StatusBadRequest)
		return
	}
	var since *timestamppb.Timestamp
	if raw := strings.TrimSpace(q.Get("since")); raw != "" {
		seconds, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			http.Error(w, "invalid since", http.StatusBadRequest)
			return
		}
		since = &timestamppb.Timestamp{Seconds: seconds}
	}
	var flashedBuild *int64
	if raw := strings.TrimSpace(q.Get("flashed_build")); raw != "" {
		build, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || build <= 0 {
			http.Error(w, "invalid flashed_build", http.StatusBadRequest)
			return
		}
		if since == nil {
			http.Error(w, "missing since", http.StatusBadRequest)
			return
		}
		flashedBuild = &build
	}
	resp, err := app.api.GetBrowserFlashCheckIn(r.Context(), deviceID, since)
	if err != nil {
		app.writeBrowserFlashAPIError(w, r, err)
		return
	}
	body := map[string]any{
		"reported":     resp.GetReported(),
		"build_number": resp.GetBuildNumber(),
	}
	if resp.GetReportedAt() != nil {
		body["reported_at"] = resp.GetReportedAt().AsTime().UTC().Format("2006-01-02T15:04:05Z")
	}
	if flashedBuild != nil {
		eval := browserflash.EvaluateBrowserFlashCheckIn(*flashedBuild, resp.GetBuildNumber(), resp.GetReported(), since.AsTime(), time.Now())
		body["state"] = string(eval.State)
		body["message"] = eval.Message
		steps := eval.NextSteps
		if steps == nil {
			steps = []string{}
		}
		body["next_steps"] = steps
	}
	writeBrowserFlashJSON(w, body)
}

type browserFlashEnrolmentCodeResponse struct {
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// handleBrowserFlashEnrolmentCode issues a fresh one-time enrolment code for
// the flashing user (POST /flash/enrolment-code). The code is returned once,
// is never logged, and the response must not be cached.
func (app *App) handleBrowserFlashEnrolmentCode(w http.ResponseWriter, r *http.Request) {
	setBrowserFlashHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	resp, err := app.api.CreateEnrolmentCode(r.Context())
	if err != nil {
		app.writeBrowserFlashAPIError(w, r, err)
		return
	}
	body := browserFlashEnrolmentCodeResponse{Code: resp.GetCode()}
	if resp.GetExpiresAt() != nil {
		body.ExpiresAt = resp.GetExpiresAt().AsTime().UTC().Format(time.RFC3339)
	}
	writeBrowserFlashJSON(w, body)
}

func browserFlashRefusalReason(reason leaflabapipb.BrowserFlashReleaseRefusal) string {
	switch reason {
	case leaflabapipb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_NO_COMPLETE_RELEASE:
		return string(browserflash.RefusalNoCompleteRelease)
	case leaflabapipb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_INCOMPATIBLE_CHIP:
		return string(browserflash.RefusalIncompatibleChip)
	default:
		return ""
	}
}

func (app *App) writeBrowserFlashAPIError(w http.ResponseWriter, r *http.Request, err error) {
	if app.redirectToLoginOnUnauthenticated(w, r, err) {
		return
	}
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		// A household member flashings the owner's board: say the action
		// belongs to the owner and write nothing (FR 97f0781c).
		app.log().Info("browser flash refused, belongs to the owner", "path", r.URL.Path)
		http.Error(w, refusal, http.StatusForbidden)
		return
	}
	app.log().Info("browser flash API call failed", "path", r.URL.Path, "err", err)
	http.Error(w, err.Error(), http.StatusBadGateway)
}

func writeBrowserFlashJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
