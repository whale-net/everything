// Package browserflash implements the device-side pieces of LeafLab browser
// flashing: NVS partition parsing and power-safe setting updates, the initial
// identity partition image, and the ordered write plan for a flash set.
//
// The package is pure Go with no network, serial or logging code, so it
// compiles for GOOS=js GOARCH=wasm and can also be tested natively.
package browserflash
