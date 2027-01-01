//go:build js && wasm

// Command browserflash_wasm is the wasm module the browser flash page
// loads. The JS adapter (browser_flash.js) owns the serial port and
// esptool-js; this module owns the release lookup, part download and
// digest verification flow.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"github.com/whale-net/everything/leaflab/browserflash"
)

// jsSerialFlasher adapts window.leafLabSerialAdapter to browserflash's
// SerialFlasher. The adapter is the only code that talks to the board.
type jsSerialFlasher struct {
	adapter js.Value
}

func (f jsSerialFlasher) call(name string, args ...any) (js.Value, error) {
	fn := f.adapter.Get(name)
	if fn.Type() != js.TypeFunction {
		return js.Value{}, fmt.Errorf("serial adapter has no %s operation", name)
	}
	return await(fn.Invoke(args...))
}

func (f jsSerialFlasher) Chip(context.Context) (string, error) {
	v, err := f.call("chip")
	if err != nil {
		return "", err
	}
	return valueString(v), nil
}

func (f jsSerialFlasher) FlashSize(context.Context) (string, error) {
	v, err := f.call("flashSize")
	if err != nil {
		return "", err
	}
	return valueString(v), nil
}

func (f jsSerialFlasher) MAC(context.Context) (string, error) {
	v, err := f.call("mac")
	if err != nil {
		return "", err
	}
	return valueString(v), nil
}

func (f jsSerialFlasher) Read(ctx context.Context, address, length uint32) ([]byte, error) {
	return f.ReadWithProgress(ctx, address, length, nil)
}

// ReadWithProgress passes the adapter a JS callback that receives the bytes
// read so far in this transfer.
func (f jsSerialFlasher) ReadWithProgress(_ context.Context, address, length uint32, onBytes browserflash.ByteCallback) ([]byte, error) {
	cb, release := byteCallbackArg(onBytes)
	defer release()
	v, err := f.call("read", int(address), int(length), cb)
	if err != nil {
		return nil, err
	}
	return valueBytes(v), nil
}

func (f jsSerialFlasher) Write(ctx context.Context, address uint32, data []byte) error {
	return f.WriteWithProgress(ctx, address, data, nil)
}

func (f jsSerialFlasher) WriteWithProgress(_ context.Context, address uint32, data []byte, onBytes browserflash.ByteCallback) error {
	u8 := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(u8, data)
	cb, release := byteCallbackArg(onBytes)
	defer release()
	_, err := f.call("write", int(address), u8, cb)
	return err
}

func (f jsSerialFlasher) EraseAll(context.Context) error {
	_, err := f.call("eraseAll")
	return err
}

func (f jsSerialFlasher) Verify(ctx context.Context) error {
	return f.VerifyWithProgress(ctx, nil)
}

func (f jsSerialFlasher) VerifyWithProgress(_ context.Context, onBytes browserflash.ByteCallback) error {
	cb, release := byteCallbackArg(onBytes)
	defer release()
	_, err := f.call("verify", cb)
	return err
}

// byteCallbackArg wraps onBytes as a JS function for the adapter. The returned
// release must run once the adapter call has returned.
func byteCallbackArg(onBytes browserflash.ByteCallback) (js.Value, func()) {
	if onBytes == nil {
		return js.Null(), func() {}
	}
	fn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) >= 2 {
			onBytes(int64(args[0].Float()), int64(args[1].Float()))
		}
		return nil
	})
	return fn.Value, fn.Release
}

// progressArg returns a reporter that calls the JS function at args[i] with
// each update as a JSON string, or nil when no function was passed.
func progressArg(args []js.Value, i int) browserflash.ProgressReporter {
	if len(args) <= i || args[i].Type() != js.TypeFunction {
		return nil
	}
	fn := args[i]
	return func(p browserflash.Progress) {
		payload, err := browserflash.ProgressPayload(p)
		if err != nil {
			return
		}
		fn.Invoke(string(payload))
	}
}

// httpPartFetcher downloads release parts from LeafLab's own origin using
// the browser's fetch. It never sends board secrets anywhere.
type browserFlashBoardResponse struct {
	Known                             bool   `json:"known"`
	Ownership                         string `json:"ownership"`
	DisplayName                       string `json:"display_name"`
	HasCurrentOwnerAndValidCredential bool   `json:"has_current_owner_and_valid_credential"`
}

type httpBoardChecker struct{}

func (httpBoardChecker) CheckBoard(_ context.Context, deviceID string) (browserflash.BoardCheck, error) {
	endpoint := "/flash/board?device_id=" + url.QueryEscape(deviceID)
	var resp browserFlashBoardResponse
	if err := fetchJSON(endpoint, &resp); err != nil {
		return browserflash.BoardCheck{}, err
	}
	return browserflash.BoardCheck{
		Known:                             resp.Known,
		Ownership:                         parseBoardOwnership(resp.Ownership),
		DisplayName:                       resp.DisplayName,
		HasCurrentOwnerAndValidCredential: resp.HasCurrentOwnerAndValidCredential,
	}, nil
}

func parseBoardOwnership(raw string) browserflash.BoardOwnership {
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
	case "UNSPECIFIED":
		return browserflash.OwnershipUnspecified
	default:
		return browserflash.OwnershipUnspecified
	}
}

type browserFlashEnrolmentCodeResponse struct {
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

type httpEnrolmentCodeIssuer struct{}

// IssueEnrolmentCode requests a fresh one-time code over POST to LeafLab's
// own origin; the code is never logged or put in a URL.
func (httpEnrolmentCodeIssuer) IssueEnrolmentCode(context.Context) (browserflash.EnrolmentCode, error) {
	init := js.Global().Get("Object").New()
	init.Set("method", "POST")
	resp, err := await(js.Global().Call("fetch", "/flash/enrolment-code", init))
	if err != nil {
		return browserflash.EnrolmentCode{}, err
	}
	if !resp.Get("ok").Bool() {
		return browserflash.EnrolmentCode{}, browserflash.ServerStatusError{Method: "POST", Endpoint: "/flash/enrolment-code", Status: resp.Get("status").Int()}
	}
	buf, err := await(resp.Call("arrayBuffer"))
	if err != nil {
		return browserflash.EnrolmentCode{}, err
	}
	var body browserFlashEnrolmentCodeResponse
	if err := json.Unmarshal(valueBytes(js.Global().Get("Uint8Array").New(buf)), &body); err != nil {
		// The body holds the enrolment code, so its parse error is not passed on.
		return browserflash.EnrolmentCode{}, browserflash.ErrBadServerResponse
	}
	if strings.TrimSpace(body.Code) == "" {
		return browserflash.EnrolmentCode{}, browserflash.ErrBadServerResponse
	}
	issued := browserflash.EnrolmentCode{Code: body.Code}
	if body.ExpiresAt != "" {
		if expires, err := time.Parse(time.RFC3339, body.ExpiresAt); err == nil {
			issued.ExpiresAt = expires
		}
	}
	return issued, nil
}

type httpPartFetcher struct{}

func (httpPartFetcher) FetchPart(_ context.Context, releaseID int64, partName string) ([]byte, error) {
	endpoint := fmt.Sprintf("/flash/part?release_id=%d&part_name=%s", releaseID, url.QueryEscape(partName))
	return fetchBytes(endpoint)
}

func fetchBytes(endpoint string) ([]byte, error) {
	v, err := await(js.Global().Call("fetch", endpoint))
	if err != nil {
		return nil, err
	}
	if !v.Get("ok").Bool() {
		return nil, browserflash.ServerStatusError{Method: "GET", Endpoint: endpoint, Status: v.Get("status").Int()}
	}
	buf, err := await(v.Call("arrayBuffer"))
	if err != nil {
		return nil, err
	}
	return valueBytes(js.Global().Get("Uint8Array").New(buf)), nil
}

func fetchJSON(endpoint string, out any) error {
	body, err := fetchBytes(endpoint)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return browserflash.ErrBadServerResponse
	}
	return nil
}

// failureReason words a LeafLab-side flow error for the page and logs its technical text.
func failureReason(subject string, err error) string {
	logFlowDetail(subject, err)
	return browserflash.PlainFailureReason(subject, err)
}

// boardReason words a failed read from the connected board and logs its technical text.
func boardReason(subject string, err error) string {
	logFlowDetail(subject, err)
	return browserflash.PlainBoardReason(subject)
}

// logFlowDetail sends the technical text of a flow error to the browser console.
func logFlowDetail(subject string, err error) {
	if err == nil {
		return
	}
	js.Global().Get("console").Call("error", "LeafLab flash: "+subject+" Technical detail: "+err.Error())
}

// await bridges a JavaScript Promise to Go. It must run inside a goroutine
// spawned by an exported promise; the main Go goroutine never blocks on it.
func await(promise js.Value) (js.Value, error) {
	results := make(chan awaitResult, 1)
	var fulfilled, rejected js.Func
	fulfilled = js.FuncOf(func(_ js.Value, args []js.Value) any {
		var value js.Value
		if len(args) > 0 {
			value = args[0]
		}
		results <- awaitResult{value: value}
		return nil
	})
	rejected = js.FuncOf(func(_ js.Value, args []js.Value) any {
		err := errors.New("browser operation failed")
		if len(args) > 0 && !args[0].IsUndefined() && !args[0].IsNull() {
			reason := args[0]
			if msg := reason.Get("message"); msg.Type() == js.TypeString && msg.String() != "" {
				err = errors.New(msg.String())
			} else {
				err = errors.New(valueString(reason))
			}
		}
		results <- awaitResult{err: err}
		return nil
	})
	promise.Call("then", fulfilled, rejected)
	result := <-results
	fulfilled.Release()
	rejected.Release()
	return result.value, result.err
}

type awaitResult struct {
	value js.Value
	err   error
}

func valueString(v js.Value) string {
	if v.Type() == js.TypeNull || v.Type() == js.TypeUndefined {
		return ""
	}
	return v.String()
}

func valueBytes(v js.Value) []byte {
	if v.Type() == js.TypeNull || v.Type() == js.TypeUndefined {
		return nil
	}
	length := v.Get("byteLength")
	if length.Type() != js.TypeNumber {
		return nil
	}
	out := make([]byte, length.Int())
	js.CopyBytesToGo(out, v)
	return out
}

type sessionState struct {
	chip         string
	flashSize    string
	mac          string
	deviceID     string
	preview      browserflash.ReleasePreview
	previewReady bool

	// Guarded write state kept in page memory across a retry; the sticker
	// password is never sent to the server.
	guard           browserflash.WriteGuard
	guardReady      bool
	boardNVS        []byte
	flashSet        browserflash.FlashSet
	flashSetReady   bool
	identityImage   []byte
	stickerPassword string
}

var (
	sessionMu sync.Mutex
	session   sessionState
	// sessionGen counts abandoned attempts. A flow writes session only while no
	// abandon happened since it started, so a late result cannot overwrite a newer connect.
	sessionGen uint64
)

func currentSessionGen() uint64 {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	return sessionGen
}

// abandonFlows marks every flow started so far as stale.
func abandonFlows() {
	sessionMu.Lock()
	sessionGen++
	sessionMu.Unlock()
}

// flowCall is the page state captured synchronously when JS calls an exported
// flow, so a late flow keeps its own generation and serial adapter.
type flowCall struct {
	gen     uint64
	adapter js.Value
}

func (c flowCall) attempt() browserflash.Attempt {
	gen := c.gen
	return browserflash.NewAttempt(func() bool { return currentSessionGen() == gen })
}

// rawFlasher is the serial adapter without the attempt gate. Pass it only to
// an attempt's RunGuardedFlash, which gates it.
func (c flowCall) rawFlasher() browserflash.SerialFlasher {
	return jsSerialFlasher{adapter: c.adapter}
}

// flasher is the serial adapter gated on this call's attempt.
func (c flowCall) flasher() browserflash.SerialFlasher {
	return c.attempt().Flasher(c.rawFlasher())
}

// markErasedSticker tells the page that this write erased the board, so any
// sticker password it still shows for the board is destroyed.
func markErasedSticker(out map[string]any, erased bool) {
	if erased {
		out["sticker_password_erased"] = true
	}
}

// abandonedState is the result of a flow whose attempt the page gave up on. The page ignores it.
func abandonedState() map[string]any {
	return map[string]any{
		"state":   "abandoned",
		"message": "This flash attempt was abandoned, so its result is ignored.",
	}
}

func previewFlow(call flowCall, args []js.Value) map[string]any {
	gen := call.gen
	attempt := call.attempt()
	report := progressArg(args, 0)
	flasher := call.flasher()
	ctx := context.Background()

	report.Step(browserflash.StepCheckBoard)
	rawChip, err := flasher.Chip(ctx)
	if attempt.Check() != nil {
		return abandonedState()
	}
	if err != nil {
		return errorStateAt(browserflash.StepCheckBoard, boardReason("Could not read the board's chip type.", err))
	}
	chip := browserflash.NormalizeChipType(rawChip)
	if chip == "" {
		return errorStateAt(browserflash.StepCheckBoard, boardReason("Could not read the board's chip type.", nil))
	}
	rawFlashSize, err := flasher.FlashSize(ctx)
	if attempt.Check() != nil {
		return abandonedState()
	}
	if err != nil {
		return errorStateAt(browserflash.StepCheckBoard, boardReason("Could not read the board's flash size.", err))
	}
	flashSize := browserflash.NormalizeFlashSize(rawFlashSize)
	if flashSize == "" {
		return errorStateAt(browserflash.StepCheckBoard, boardReason("Could not read the board's flash size.", nil))
	}
	mac, err := flasher.MAC(ctx)
	if attempt.Check() != nil {
		return abandonedState()
	}
	if err != nil {
		return errorStateAt(browserflash.StepCheckBoard, boardReason("Could not read the board's MAC address.", err))
	}
	deviceID, err := browserflash.DeviceIDFromMACString(mac)
	if err != nil {
		return errorStateAt(browserflash.StepCheckBoard, boardReason("Could not read the board's MAC address.", err))
	}

	report.Step(browserflash.StepDownloadRelease)
	endpoint := "/flash/release?chip_type=" + url.QueryEscape(chip) + "&flash_size=" + url.QueryEscape(flashSize)
	var preview browserflash.ReleasePreview
	err = fetchJSON(endpoint, &preview)
	if attempt.Check() != nil {
		return abandonedState()
	}
	if err != nil {
		return errorStateAt(browserflash.StepDownloadRelease, failureReason("Could not look up the firmware for this board.", err))
	}
	result := browserflash.PreviewRelease(preview)

	sessionMu.Lock()
	previous := session
	next := sessionState{
		chip:         chip,
		flashSize:    flashSize,
		mac:          mac,
		deviceID:     deviceID,
		preview:      preview,
		previewReady: result.Ready,
	}
	if previous.deviceID == deviceID {
		next.stickerPassword = previous.stickerPassword
		next.identityImage = previous.identityImage
	}
	if sessionGen == gen {
		session = next
	}
	sessionMu.Unlock()

	state := "preview"
	if !result.Ready {
		state = "refused"
	}
	out := map[string]any{
		"state":          state,
		"step":           string(browserflash.StepDownloadRelease),
		"message":        result.Message,
		"build_number":   result.BuildNumber,
		"release_id":     result.ReleaseID,
		"refusal_reason": string(result.Reason),
		"chip":           chip,
		"flash_size":     flashSize,
		"mac":            mac,
		"device_id":      deviceID,
	}
	if len(result.Parts) > 0 {
		out["parts"] = result.Parts
	}
	return out
}

func downloadFlow(call flowCall, args []js.Value) map[string]any {
	gen := call.gen
	attempt := call.attempt()
	sessionMu.Lock()
	current := session
	sessionMu.Unlock()
	if !current.previewReady {
		return errorStateAt(browserflash.StepDownloadRelease, "No compatible release has been checked for this board yet.")
	}
	progressArg(args, 0).Step(browserflash.StepDownloadRelease)
	flashSet, err := browserflash.DownloadFlashSet(context.Background(), current.chip, current.flashSize, current.preview, httpPartFetcher{})
	if attempt.Check() != nil {
		return abandonedState()
	}
	if err != nil {
		return errorStateAt(browserflash.StepDownloadRelease, failureReason("Could not download the firmware.", err))
	}
	sessionMu.Lock()
	if sessionGen == gen && session.deviceID == current.deviceID {
		session.flashSet = flashSet
		session.flashSetReady = true
	}
	sessionMu.Unlock()
	return map[string]any{
		"state":        "verified",
		"build_number": current.preview.BuildNumber,
		"release_id":   current.preview.ReleaseID,
		"chip":         current.chip,
		"flash_size":   current.flashSize,
		"mac":          current.mac,
		"device_id":    current.deviceID,
		"message": fmt.Sprintf(
			"Build %d is downloaded and all %d parts are verified. Nothing has been written to the board.",
			current.preview.BuildNumber, len(flashSet.Parts)),
	}
}

func confirmationMap(c browserflash.Confirmation) map[string]any {
	out := map[string]any{
		"mode":        string(c.Mode),
		"required":    c.Required,
		"destructive": c.Destructive,
		"board_name":  c.BoardName,
		"statement":   c.Statement,
	}
	if c.Kept != nil {
		out["kept"] = c.Kept
	}
	if c.Replaced != nil {
		out["replaced"] = c.Replaced
	}
	if c.Destroyed != nil {
		out["destroyed"] = c.Destroyed
	}
	return out
}

func guardResponse(current sessionState, guard browserflash.WriteGuard, sticker string) map[string]any {
	out := map[string]any{
		"allowed":                                guard.Allowed,
		"refusal":                                string(guard.Refusal),
		"message":                                guard.Message,
		"existing":                               guard.Existing,
		"display_name":                           guard.DisplayName,
		"default_mode":                           string(guard.DefaultMode),
		"ownership":                              string(guard.Ownership),
		"has_identity":                           guard.Board.HasIdentity,
		"has_credential":                         guard.Board.HasCredential,
		"has_sticker_password":                   guard.Board.HasStickerPassword,
		"has_stored_wifi":                        guard.Board.HasStoredWifi,
		"has_current_owner_and_valid_credential": guard.HasCurrentOwnerAndValidCredential,
		"device_id":                              current.deviceID,
		"chip":                                   current.chip,
		"flash_size":                             current.flashSize,
		"mac":                                    current.mac,
		"build_number":                           current.preview.BuildNumber,
		"release_id":                             current.preview.ReleaseID,
	}
	if sticker != "" {
		out["sticker_password"] = sticker
		out["sticker_password_available"] = true
	}
	if !guard.Allowed {
		out["state"] = "guard_refused"
		return out
	}
	out["state"] = "guard_allowed"
	out["routine_confirmation"] = confirmationMap(browserflash.RoutineConfirmation(guard))
	out["reenrol_confirmation"] = confirmationMap(browserflash.ReenrolConfirmation(guard))
	return out
}

// refreshedStickerPassword re-reads the board's sticker password when the
// session already knows one. It awaits the board, so callers must not hold sessionMu.
func refreshedStickerPassword(ctx context.Context, flasher browserflash.SerialFlasher, known string, report browserflash.ProgressReporter) string {
	if known == "" {
		return known
	}
	if pw, ok, err := browserflash.ReadStickerPasswordWithProgress(ctx, flasher, report); err == nil && ok {
		return pw
	}
	return known
}

func guardFlow(call flowCall, args []js.Value) map[string]any {
	gen := call.gen
	attempt := call.attempt()
	sessionMu.Lock()
	current := session
	sessionMu.Unlock()
	if !current.previewReady {
		return errorStateAt(browserflash.StepCheckBoard, "No compatible release has been checked for this board yet.")
	}

	flasher := call.flasher()
	ctx := context.Background()

	report := progressArg(args, 0)
	report.Step(browserflash.StepCheckBoard)
	nvs, _, readErr := browserflash.ReadBoardPartitionsWithProgress(ctx, flasher, report)
	guard, guardErr := browserflash.CheckWriteGuardWithProgress(ctx, flasher, httpBoardChecker{}, current.deviceID, report)
	if attempt.Check() != nil {
		return abandonedState()
	}
	if readErr != nil || guardErr != nil {
		guard = browserflash.WriteGuard{
			Allowed: false,
			Refusal: browserflash.GuardRefusedCannotTell,
			Message: browserflash.CannotTellMessage,
		}
	}

	sessionMu.Lock()
	known := session.stickerPassword
	sessionMu.Unlock()
	refreshed := refreshedStickerPassword(ctx, flasher, known, report)
	if attempt.Check() != nil {
		return abandonedState()
	}

	sessionMu.Lock()
	if sessionGen == gen {
		session.guard = guard
		session.guardReady = true
		if readErr == nil {
			session.boardNVS = nvs
		}
		if known != "" {
			session.stickerPassword = refreshed
		}
	}
	sticker := session.stickerPassword
	current = session
	sessionMu.Unlock()

	return guardResponse(current, guard, sticker)
}

type flashWriteRequest struct {
	Mode         string                             `json:"mode"`
	Confirmed    bool                               `json:"confirmed"`
	WiFiSSID     string                             `json:"wifi_ssid"`
	WiFiPassword string                             `json:"wifi_password"`
	Overrides    browserflash.ProvisioningOverrides `json:"overrides"`
}

func parseWriteRequest(args []js.Value) flashWriteRequest {
	var req flashWriteRequest
	if len(args) == 0 {
		return req
	}
	arg := args[0]
	if arg.Type() == js.TypeString {
		_ = json.Unmarshal([]byte(arg.String()), &req)
		return req
	}
	if arg.Type() == js.TypeObject && !arg.IsNull() {
		if raw := js.Global().Get("JSON").Call("stringify", arg); raw.Type() == js.TypeString {
			_ = json.Unmarshal([]byte(raw.String()), &req)
		}
	}
	return req
}

func writeFlow(call flowCall, args []js.Value) map[string]any {
	request := parseWriteRequest(args)
	requestedMode, confirmed := request.Mode, request.Confirmed
	report := progressArg(args, 1)
	gen := call.gen
	attempt := call.attempt()

	sessionMu.Lock()
	current := session
	sessionMu.Unlock()
	if !current.previewReady {
		return errorStateAt(browserflash.StepCheckBoard, "No compatible release has been checked for this board yet.")
	}

	flasher := call.flasher()
	ctx := context.Background()

	report.Step(browserflash.StepCheckBoard)
	nvs, _, readErr := browserflash.ReadBoardPartitionsWithProgress(ctx, flasher, report)
	guard, guardErr := browserflash.CheckWriteGuardWithProgress(ctx, flasher, httpBoardChecker{}, current.deviceID, report)
	if attempt.Check() != nil {
		return abandonedState()
	}
	if readErr != nil || guardErr != nil {
		guard = browserflash.WriteGuard{
			Allowed: false,
			Refusal: browserflash.GuardRefusedCannotTell,
			Message: browserflash.CannotTellMessage,
		}
	}

	sessionMu.Lock()
	known := session.stickerPassword
	sessionMu.Unlock()
	refreshed := refreshedStickerPassword(ctx, flasher, known, report)
	if attempt.Check() != nil {
		return abandonedState()
	}

	sessionMu.Lock()
	if sessionGen == gen {
		session.guard = guard
		session.guardReady = true
		if readErr == nil {
			session.boardNVS = nvs
		}
		if known != "" {
			session.stickerPassword = refreshed
		}
	}
	sticker := session.stickerPassword
	current = session
	sessionMu.Unlock()

	if !guard.Allowed || readErr != nil {
		return guardResponse(current, guard, sticker)
	}

	flashSet := current.flashSet
	if !current.flashSetReady || len(flashSet.Parts) == 0 {
		report.Step(browserflash.StepDownloadRelease)
		var err error
		flashSet, err = browserflash.DownloadFlashSet(ctx, current.chip, current.flashSize, current.preview, httpPartFetcher{})
		if attempt.Check() != nil {
			return abandonedState()
		}
		if err != nil {
			return errorStateAt(browserflash.StepDownloadRelease, failureReason("Could not download the firmware.", err))
		}
		sessionMu.Lock()
		if sessionGen == gen {
			session.flashSet = flashSet
			session.flashSetReady = true
		}
		sessionMu.Unlock()
	}

	mode := browserflash.Mode(strings.TrimSpace(requestedMode))
	if mode == "" {
		mode = guard.DefaultMode
	}
	settings, err := browserflash.ProvisioningChanges(guard.Board, mode, browserflash.ProvisioningInput{
		WiFiSSID:     request.WiFiSSID,
		WiFiPassword: request.WiFiPassword,
		Overrides:    request.Overrides,
	})
	var settingsErr *browserflash.SettingsError
	if errors.As(err, &settingsErr) {
		// Nothing is written yet; the page keeps the form so the owner can correct the setting.
		return map[string]any{
			"state":   "settings_error",
			"message": settingsErr.Message,
			"outcome": browserflash.SettingsOutcome(settingsErr.Message),
		}
	}
	if err != nil {
		return errorStateAt(browserflash.StepCheckBoard, settingsFallbackReason(err))
	}
	if browserflash.NeedsEnrolmentCode(guard, mode) {
		report.Step(browserflash.StepEnrolmentCode)
		issued, err := (httpEnrolmentCodeIssuer{}).IssueEnrolmentCode(ctx)
		if attempt.Check() != nil {
			return abandonedState()
		}
		if err != nil {
			return errorStateAt(browserflash.StepEnrolmentCode, failureReason("Could not get an enrolment code from LeafLab.", err))
		}
		settings = browserflash.WithEnrolmentCode(settings, issued.Code)
	}
	opts := browserflash.PlanOptions{NVS: current.boardNVS, Settings: settings}
	if len(opts.NVS) == 0 {
		opts.NVS = nvs
	}
	if mode == browserflash.ModeNewBoard || mode == browserflash.ModeReenrol {
		identityImage := current.identityImage
		if len(identityImage) == 0 {
			img, err := browserflash.NewIdentityImage()
			if err != nil {
				return errorStateAt(browserflash.StepCheckBoard, identityReason(err))
			}
			identityImage = img.Image
			sessionMu.Lock()
			if sessionGen == gen && session.deviceID == current.deviceID {
				session.identityImage = identityImage
			}
			sessionMu.Unlock()
		}
		opts.Identity = identityImage
	}
	if attempt.Check() != nil {
		return abandonedState()
	}
	// Once the whole-board erase begins, the old sticker password is destroyed and must not be shown again.
	erased := false
	eraseReport := browserflash.OnEraseStart(report, func() {
		erased = true
		sessionMu.Lock()
		if sessionGen == gen {
			session.stickerPassword = ""
		}
		sessionMu.Unlock()
	})
	// The attempt gates every board call made by the guarded write.
	result, err := attempt.RunGuardedFlash(ctx, call.rawFlasher(), guard, flashSet, opts, mode, confirmed, eraseReport)
	if attempt.Check() != nil {
		return abandonedState()
	}
	if erased {
		sticker = ""
	}
	if err != nil {
		// The guarded write reports its own plain wording; the raw error stays on the console.
		logFlowDetail("The guarded flash stopped.", err)
		message := browserflash.PreWriteReason(err)
		if result.Message != "" {
			message = result.Message
		}
		out := map[string]any{
			"state":             "error",
			"message":           message,
			"verified":          false,
			"board_may_not_run": result.BoardMayNotRun,
		}
		if result.NothingWritten {
			out["step"] = string(result.FailedStep)
			out["outcome"] = result.Outcome
		}
		markErasedSticker(out, erased)
		if sticker != "" {
			out["sticker_password"] = sticker
			out["sticker_password_available"] = true
		}
		return out
	}
	if result.StickerPasswordAvailable && result.StickerPassword != "" {
		sticker = result.StickerPassword
		sessionMu.Lock()
		if sessionGen == gen {
			session.stickerPassword = result.StickerPassword
		}
		sessionMu.Unlock()
	}
	if !result.Verified {
		out := map[string]any{
			"state":             "failed",
			"step":              string(result.FailedStep),
			"message":           result.Message,
			"verified":          false,
			"board_may_not_run": result.BoardMayNotRun,
			"failed_segment":    result.FailedSegment,
			"detail":            result.Detail,
			"device_id":         current.deviceID,
		}
		markErasedSticker(out, erased)
		if sticker != "" {
			out["sticker_password"] = sticker
			out["sticker_password_available"] = true
		}
		return out
	}
	if browserflash.DiscardsIdentityAfterWrite(mode, result.Verified) {
		sessionMu.Lock()
		if sessionGen == gen && session.deviceID == current.deviceID {
			session.identityImage = nil
		}
		sessionMu.Unlock()
	}
	out := map[string]any{
		"state":             "written",
		"message":           result.Message,
		"verified":          true,
		"board_may_not_run": false,
		"build_number":      current.preview.BuildNumber,
		"device_id":         current.deviceID,
	}
	markErasedSticker(out, erased)
	if sticker != "" {
		out["sticker_password"] = sticker
		out["sticker_password_available"] = true
	}
	return out
}

// stickerFlow decides whether the connected board's stored sticker password
// may be shown. It reads the board and LeafLab's ownership check, not a release,
// so it works with no release or an incompatible chip.
func stickerFlow(call flowCall, args []js.Value) map[string]any {
	attempt := call.attempt()
	flasher := call.flasher()
	ctx := context.Background()

	input := browserflash.StickerInput{}
	report := progressArg(args, 0)
	report.Step(browserflash.StepCheckBoard)
	board, readErr := browserflash.ReadStickerBoardWithProgress(ctx, flasher, report)
	input.BoardReadErr = readErr
	input.Board = board

	mac, macErr := flasher.MAC(ctx)
	var deviceID string
	if macErr == nil {
		deviceID, macErr = browserflash.DeviceIDFromMACString(mac)
	}
	if readErr == nil && macErr == nil {
		input.Check, input.CheckErr = httpBoardChecker{}.CheckBoard(ctx, deviceID)
	} else if macErr != nil {
		input.CheckErr = macErr
	}
	if attempt.Check() != nil {
		return abandonedState()
	}

	view := browserflash.DecideSticker(input)
	out := map[string]any{
		"state":       "sticker",
		"device_id":   deviceID,
		"shown":       view.Show,
		"reason":      string(view.Reason),
		"message":     view.Message,
		"what_to_try": view.WhatToTry,
	}
	if view.Show {
		out["sticker_password"] = view.Password
	}
	return out
}

// stickerFileFlow builds the downloadable sticker record for a board. It takes
// the device ID and password as arguments; nothing is sent to LeafLab.
func stickerFileFlow(_ flowCall, args []js.Value) map[string]any {
	if len(args) < 2 {
		return errorState("The sticker file needs a device ID and password.")
	}
	file, err := browserflash.BuildStickerFile(valueString(args[0]), valueString(args[1]))
	if err != nil {
		return errorState(err.Error())
	}
	return map[string]any{
		"state":   "sticker_file",
		"name":    file.Name,
		"content": file.Content,
	}
}

// settingsFallbackReason words a settings problem that is not a named field error.
func settingsFallbackReason(err error) string {
	logFlowDetail("Checking the Wi-Fi and override settings.", err)
	return "Check the Wi-Fi and override settings, then press Flash board again."
}

// identityReason words a failure to make the new board identity.
func identityReason(err error) string {
	logFlowDetail("Making a new board identity.", err)
	return "Could not make a new board identity. Reload the page and try again."
}

// errorStateAt is an error result that stopped at step, so the page can name the step.
func errorStateAt(step browserflash.FlowStep, message string) map[string]any {
	out := errorState(message)
	out["step"] = string(step)
	return out
}

func errorState(message string) map[string]any {
	return map[string]any{
		"state":   "error",
		"message": message,
	}
}

func promiseExport(run func(flowCall, []js.Value) map[string]any) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) any {
		callArgs := append([]js.Value(nil), args...)
		// Capture the generation and adapter now, before any await, so a late flow cannot pick up a newer connect.
		call := flowCall{gen: currentSessionGen(), adapter: js.Global().Get("leafLabSerialAdapter")}
		var executor js.Func
		executor = js.FuncOf(func(_ js.Value, pargs []js.Value) any {
			resolve := pargs[0]
			go func() {
				result := runSafely(func() map[string]any { return run(call, callArgs) })
				payload, err := json.Marshal(result)
				if err != nil {
					payload = []byte(`{"state":"error","message":"Could not encode the flash result."}`)
				}
				resolve.Invoke(string(payload))
				executor.Release()
			}()
			return nil
		})
		return js.Global().Get("Promise").New(executor)
	})
}

func runSafely(run func() map[string]any) (out map[string]any) {
	defer func() {
		if r := recover(); r != nil {
			logFlowDetail("The flash tool stopped unexpectedly.", fmt.Errorf("%v", r))
			out = errorState("The flash tool stopped unexpectedly. Reload the page and try again.")
		}
	}()
	return run()
}

func main() {
	api := js.Global().Get("Object").New()
	api.Set("preview", promiseExport(previewFlow))
	api.Set("download", promiseExport(downloadFlow))
	api.Set("guard", promiseExport(guardFlow))
	api.Set("write", promiseExport(writeFlow))
	api.Set("sticker", promiseExport(stickerFlow))
	api.Set("stickerFile", promiseExport(stickerFileFlow))
	api.Set("stepLabel", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return browserflash.StepLabel("")
		}
		return browserflash.StepLabel(browserflash.FlowStep(valueString(args[0])))
	}))
	// abandon marks in-flight flows stale after the page gives up on a stalled step.
	api.Set("abandon", js.FuncOf(func(_ js.Value, _ []js.Value) any {
		abandonFlows()
		return nil
	}))
	api.Set("stallLimitMs", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return float64(0)
		}
		return float64(browserflash.StallLimit(browserflash.FlowStep(valueString(args[0]))).Milliseconds())
	}))
	// flowOutcome(state, step, message) names the ending for an error or refused flow result.
	api.Set("flowOutcome", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var state, step, message string
		if len(args) > 0 {
			state = valueString(args[0])
		}
		if len(args) > 1 {
			step = valueString(args[1])
		}
		if len(args) > 2 {
			message = valueString(args[2])
		}
		payload, err := json.Marshal(browserflash.OutcomeForFlowState(state, browserflash.FlowStep(step), message))
		if err != nil {
			return `{"outcome":"failed","headline":"Failed"}`
		}
		return string(payload)
	}))
	// outcome(outcome, step, reason) returns the plain-words ending as JSON.
	api.Set("outcome", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var outcome, step, reason string
		if len(args) > 0 {
			outcome = valueString(args[0])
		}
		if len(args) > 1 {
			step = valueString(args[1])
		}
		if len(args) > 2 {
			reason = valueString(args[2])
		}
		payload, err := json.Marshal(browserflash.OutcomeFor(browserflash.Outcome(outcome), browserflash.FlowStep(step), reason))
		if err != nil {
			return `{"outcome":"failed","headline":"Failed"}`
		}
		return string(payload)
	}))
	js.Global().Set("leafLabBrowserFlash", api)
	select {}
}
