//go:build js && wasm

// Command browserflash_wasm is the wasm module the browser flash page
// loads. The JS adapter (browser_flash.js) owns the serial port and
// esptool-js; this module owns the write plan and the flow.
package main

import (
	"syscall/js"

	"github.com/whale-net/everything/leaflab/browserflash"
)

func main() {
	js.Global().Set("leafLabBrowserFlash", js.ValueOf(map[string]any{
		"version": js.ValueOf("scaffold"),
	}))
	_ = browserflash.ModeRoutine
	select {}
}
