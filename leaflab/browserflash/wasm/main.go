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
	"sync"
	"syscall/js"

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

func (f jsSerialFlasher) Read(_ context.Context, address, length uint32) ([]byte, error) {
	v, err := f.call("read", int(address), int(length))
	if err != nil {
		return nil, err
	}
	return valueBytes(v), nil
}

func (f jsSerialFlasher) Write(_ context.Context, address uint32, data []byte) error {
	u8 := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(u8, data)
	_, err := f.call("write", int(address), u8)
	return err
}

func (f jsSerialFlasher) EraseAll(context.Context) error {
	_, err := f.call("eraseAll")
	return err
}

func (f jsSerialFlasher) Verify(context.Context) error {
	_, err := f.call("verify")
	return err
}

// httpPartFetcher downloads release parts from LeafLab's own origin using
// the browser's fetch. It never sends board secrets anywhere.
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
		return nil, fmt.Errorf("GET %s failed with HTTP %d", endpoint, v.Get("status").Int())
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
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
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
	stickerPassword string
}

var (
	sessionMu sync.Mutex
	session   sessionState
)

func previewFlow() map[string]any {
	flasher := jsSerialFlasher{adapter: js.Global().Get("leafLabSerialAdapter")}
	ctx := context.Background()

	rawChip, err := flasher.Chip(ctx)
	if err != nil {
		return errorState("Could not read the board's chip type: " + err.Error())
	}
	chip := browserflash.NormalizeChipType(rawChip)
	if chip == "" {
		return errorState("Could not read the board's chip type.")
	}
	rawFlashSize, err := flasher.FlashSize(ctx)
	if err != nil {
		return errorState("Could not read the board's flash size: " + err.Error())
	}
	flashSize := browserflash.NormalizeFlashSize(rawFlashSize)
	if flashSize == "" {
		return errorState("Could not read the board's flash size.")
	}
	mac, err := flasher.MAC(ctx)
	if err != nil {
		return errorState("Could not read the board's MAC address: " + err.Error())
	}
	deviceID, err := browserflash.DeviceIDFromMACString(mac)
	if err != nil {
		return errorState("Could not read the board's MAC address: " + err.Error())
	}

	endpoint := "/flash/release?chip_type=" + url.QueryEscape(chip) + "&flash_size=" + url.QueryEscape(flashSize)
	var preview browserflash.ReleasePreview
	if err := fetchJSON(endpoint, &preview); err != nil {
		return errorState("Looking up the release failed: " + err.Error())
	}
	result := browserflash.PreviewRelease(preview)

	sessionMu.Lock()
	session = sessionState{
		chip:         chip,
		flashSize:    flashSize,
		mac:          mac,
		deviceID:     deviceID,
		preview:      preview,
		previewReady: result.Ready,
	}
	sessionMu.Unlock()

	state := "preview"
	if !result.Ready {
		state = "refused"
	}
	out := map[string]any{
		"state":          state,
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

func downloadFlow() map[string]any {
	sessionMu.Lock()
	current := session
	sessionMu.Unlock()
	if !current.previewReady {
		return errorState("No compatible release has been checked for this board yet.")
	}
	flashSet, err := browserflash.DownloadFlashSet(context.Background(), current.chip, current.flashSize, current.preview, httpPartFetcher{})
	if err != nil {
		return errorState("Could not download and verify the release parts: " + err.Error())
	}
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

func guardFlow() map[string]any {
	return errorState("The guarded write flow is not implemented yet.")
}

func writeFlow() map[string]any {
	return errorState("The guarded write flow is not implemented yet.")
}

func errorState(message string) map[string]any {
	return map[string]any{
		"state":   "error",
		"message": message,
	}
}

func promiseExport(run func() map[string]any) js.Func {
	return js.FuncOf(func(_ js.Value, _ []js.Value) any {
		var executor js.Func
		executor = js.FuncOf(func(_ js.Value, args []js.Value) any {
			resolve := args[0]
			go func() {
				result := runSafely(run)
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
			out = errorState(fmt.Sprintf("The flash tool failed: %v", r))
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
	js.Global().Set("leafLabBrowserFlash", api)
	select {}
}
