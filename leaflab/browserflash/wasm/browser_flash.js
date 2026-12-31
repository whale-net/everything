// Thin serial-port adapter over esptool-js. All flash flow logic lives in
// the browserflash wasm module; this file only exposes the SerialFlasher
// operations the wasm module calls.
(function () {
  "use strict";

  function notConnected(name) {
    return Promise.reject(new Error(name + ": no serial port connected"));
  }

  const SerialFlasher = {
    chip: () => notConnected("chip"),
    flashSize: () => notConnected("flashSize"),
    mac: () => notConnected("mac"),
    read: () => notConnected("read"),
    write: () => notConnected("write"),
    eraseAll: () => notConnected("eraseAll"),
    verify: () => notConnected("verify"),
  };

  window.leafLabSerialAdapter = SerialFlasher;

  async function boot() {
    if (typeof WebAssembly === "undefined" || typeof Go === "undefined") {
      return;
    }
    const go = new Go();
    const result = await WebAssembly.instantiateStreaming(
      fetch("/flash/assets/browserflash.wasm"),
      go.importObject
    );
    go.run(result.instance);
  }

  window.addEventListener("DOMContentLoaded", () => {
    boot().catch((err) => console.error("browser flash boot failed", err));
  });
})();
