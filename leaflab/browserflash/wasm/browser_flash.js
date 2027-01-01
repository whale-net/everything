// Thin browser adapter for the LeafLab flash page: owns the serial port via
// esptool-js, boots the browserflash wasm module and renders the states the
// Go flow returns. Flow decisions live in Go (leaflab/browserflash).
import { ESPLoader, Transport } from "./esptool-js.bundle.js";

const adapterState = {
  port: null,
  transport: null,
  loader: null,
  lastWrites: [],
};

function connectedLoader() {
  if (!adapterState.loader) {
    throw new Error("No board is connected.");
  }
  return adapterState.loader;
}

function flashSizeLabel(kilobytes) {
  if (!Number.isFinite(kilobytes) || kilobytes <= 0) {
    throw new Error("Could not read the board's flash size.");
  }
  if (kilobytes % 1024 === 0) {
    return `${kilobytes / 1024}MB`;
  }
  return `${kilobytes}KB`;
}

// SerialFlasher implements the Go browserflash.SerialFlasher interface.
const SerialFlasher = {
  async connect() {
    if (!("serial" in navigator) || typeof navigator.serial.requestPort !== "function") {
      throw new Error("This browser cannot reach a USB serial port.");
    }
    const port = await navigator.serial.requestPort();
    showStepActivity("connect");
    const transport = new Transport(port, false);
    const loader = new ESPLoader({ transport, baudrate: 115200, romBaudrate: 115200 });
    try {
      await loader.main();
    } catch (err) {
      try {
        await transport.disconnect();
      } catch (_) {
        // The port never opened or already closed.
      }
      throw err;
    }
    adapterState.port = port;
    adapterState.transport = transport;
    adapterState.loader = loader;
    adapterState.lastWrites = [];
  },
  async chip() {
    const loader = connectedLoader();
    const name = loader.chip && loader.chip.CHIP_NAME ? loader.chip.CHIP_NAME : "";
    return String(name).toLowerCase();
  },
  async flashSize() {
    const loader = connectedLoader();
    return flashSizeLabel(await loader.getFlashSize());
  },
  async mac() {
    const loader = connectedLoader();
    return await loader.chip.readMac(loader);
  },
  // onBytes(received, total) is optional and reports bytes of this read.
  async read(address, length, onBytes) {
    const loader = connectedLoader();
    return await loader.readFlash(address, length, (_chunk, received) => {
      if (onBytes) {
        onBytes(received, length);
      }
    });
  },
  // onBytes(written, total) is optional and reports bytes of this segment.
  async write(address, data, onBytes) {
    const loader = connectedLoader();
    const bytes = new Uint8Array(data);
    await loader.writeFlash({
      // writeFlash takes each image as a binary string, not a Uint8Array.
      fileArray: [{ data: loader.ui8ToBstr(bytes), address }],
      flashSize: "keep",
      flashMode: "keep",
      flashFreq: "keep",
      eraseAll: false,
      compress: true,
      reportProgress: (_fileIndex, written, total) => {
        if (onBytes) {
          onBytes(written, total);
        }
      },
    });
    const existing = adapterState.lastWrites.findIndex((seg) => seg.address === address);
    const entry = { address, data: bytes };
    if (existing >= 0) {
      adapterState.lastWrites[existing] = entry;
    } else {
      adapterState.lastWrites.push(entry);
    }
  },
  async eraseAll() {
    const loader = connectedLoader();
    await loader.eraseFlash();
    adapterState.lastWrites = [];
  },
  // Restarts the board into the firmware just written and releases the port.
  async release() {
    const transport = adapterState.transport;
    adapterState.port = null;
    adapterState.transport = null;
    adapterState.loader = null;
    adapterState.lastWrites = [];
    if (!transport) {
      return;
    }
    // Pulse RTS (the chip's EN line); esptool-js's hard reset never asserts it.
    await transport.setDTR(false);
    await transport.setRTS(true);
    await new Promise((resolve) => setTimeout(resolve, 100));
    await transport.setRTS(false);
    await transport.disconnect();
  },
  // onBytes(done, total) is optional and counts bytes across every written segment.
  async verify(onBytes) {
    const loader = connectedLoader();
    if (adapterState.lastWrites.length === 0) {
      throw new Error("Nothing has been written to verify.");
    }
    const total = adapterState.lastWrites.reduce((sum, seg) => sum + seg.data.length, 0);
    let completed = 0;
    for (const segment of adapterState.lastWrites) {
      const base = completed;
      const actual = await loader.readFlash(segment.address, segment.data.length, (_chunk, received) => {
        if (onBytes) {
          onBytes(base + received, total);
        }
      });
      if (actual.length !== segment.data.length) {
        throw new Error("Read back a different length than was written.");
      }
      for (let i = 0; i < actual.length; i++) {
        if (actual[i] !== segment.data[i]) {
          throw new Error(`Read back does not match what was written at 0x${segment.address.toString(16)}.`);
        }
      }
      completed += segment.data.length;
      if (onBytes) {
        onBytes(completed, total);
      }
    }
  },
};

window.leafLabSerialAdapter = SerialFlasher;

let bootPromise = null;

function boot() {
  if (bootPromise) {
    return bootPromise;
  }
  bootPromise = (async () => {
    if (typeof WebAssembly === "undefined" || typeof Go === "undefined") {
      throw new Error("This browser cannot run the flash tool.");
    }
    const response = await fetch("/flash/assets/browserflash.wasm");
    if (!response.ok) {
      throw new Error("Could not load the flash tool.");
    }
    const bytes = await response.arrayBuffer();
    const go = new Go();
    const { instance } = await WebAssembly.instantiate(bytes, go.importObject);
    go.run(instance);
    await Promise.resolve();
    if (!window.leafLabBrowserFlash) {
      throw new Error("The flash tool did not start.");
    }
  })();
  return bootPromise;
}

function byId(id) {
  return document.getElementById(id);
}

function show(id) {
  const el = byId(id);
  if (el) {
    el.hidden = false;
  }
}

function hide(id) {
  const el = byId(id);
  if (el) {
    el.hidden = true;
  }
}

function setText(id, text) {
  const el = byId(id);
  if (el) {
    el.textContent = text;
  }
}

function setAlertStyle(id, variant) {
  const el = byId(id);
  if (el) {
    el.className = `alert alert-${variant}`;
  }
}

function setBadge(id, text, variant) {
  const el = byId(id);
  if (el) {
    el.className = `badge badge-${variant}`;
    el.textContent = text;
  }
}

function setDeviceText(state) {
  const parts = [];
  if (state.device_id) {
    parts.push(`Board ${state.device_id}`);
  }
  if (state.chip) {
    parts.push(`chip ${state.chip}`);
  }
  if (state.flash_size) {
    parts.push(`${state.flash_size} flash`);
  }
  setText("browser-flash-device", parts.join(" · "));
}

function renderError(message) {
  hide("browser-flash-port-error");
  hide("browser-flash-release");
  setText("browser-flash-error-message", message);
  show("browser-flash-error");
}

function renderPortFailure(detail) {
  hide("browser-flash-error");
  hide("browser-flash-release");
  setText("browser-flash-port-error-detail", detail || "No board could be selected or opened.");
  show("browser-flash-port-error");
}

function renderState(state) {
  if (state.state === "error") {
    renderError(state.message || "Something went wrong.");
    return;
  }
  hide("browser-flash-error");
  hide("browser-flash-port-error");
  show("browser-flash-release");
  setDeviceText(state);
  if (state.state === "refused") {
    setAlertStyle("browser-flash-release-alert", "warning");
    setBadge("browser-flash-badge", "Nothing can be installed", "warning");
    setText("browser-flash-build", "");
    setText("browser-flash-message", state.message);
    return;
  }
  if (state.state === "preview") {
    setAlertStyle("browser-flash-release-alert", "info");
    setBadge("browser-flash-badge", "Release found", "info");
    setText("browser-flash-build", `Build ${state.build_number}`);
    setText("browser-flash-message", `${state.message} Downloading and verifying the parts…`);
    return;
  }
  if (state.state === "verified") {
    setAlertStyle("browser-flash-release-alert", "success");
    setBadge("browser-flash-badge", "Downloaded and verified", "success");
    setText("browser-flash-build", `Build ${state.build_number}`);
    setText("browser-flash-message", state.message);
    return;
  }
  renderError("The flash tool returned an unexpected state.");
}

// Step labels are defined in Go (leaflab/browserflash/progress.go); the page only shows them.
function stepLabelFor(stepID) {
  const api = window.leafLabBrowserFlash;
  if (api && typeof api.stepLabel === "function") {
    return api.stepLabel(stepID);
  }
  return "Working";
}

// showActivity shows what the page is doing. spinning false is for waiting on the
// owner (port picker) and hides the spinner and bar. total 0 is an indeterminate bar.
function showActivity({ text, spinning = true, warn = false, done = 0, total = 0 }) {
  setText("browser-flash-activity-step", text);
  const spinner = byId("browser-flash-activity-spinner");
  if (spinner) {
    spinner.hidden = !spinning;
  }
  const barWrap = byId("browser-flash-progress-wrap");
  if (barWrap) {
    barWrap.hidden = !spinning;
  }
  const bar = byId("browser-flash-progress");
  const measurable = spinning && total > 0;
  if (bar) {
    if (measurable) {
      bar.max = total;
      bar.value = Math.min(done, total);
    } else {
      // A progress element with no value shows an indeterminate bar.
      bar.removeAttribute("value");
    }
  }
  setText(
    "browser-flash-activity-percent",
    measurable ? `${Math.floor((Math.min(done, total) * 100) / total)}%` : "",
  );
  const warning = byId("browser-flash-activity-warning");
  if (warning) {
    warning.hidden = !warn;
  }
  show("browser-flash-activity");
}

function showStepActivity(stepID, options = {}) {
  showActivity({ text: stepLabelFor(stepID), ...options });
}

function hideActivity() {
  hide("browser-flash-activity");
}

// writeInProgress is true from the start of a write until the write returns; it
// turns on the do-not-close warning and the leave guard.
let writeInProgress = false;

// onFlowProgress renders one JSON update that a Go flow reports.
function onFlowProgress(raw) {
  let update;
  try {
    update = JSON.parse(raw);
  } catch (err) {
    return;
  }
  showActivity({ text: update.label, warn: writeInProgress, done: update.done, total: update.total });
}

// boardBusy is true while a board operation runs. setBoardControlsBusy is the one
// place that enables and disables the controls that would start another operation.
let boardBusy = false;

function writeConfirmed() {
  const mode = currentMode();
  if (mode === "routine") {
    const box = byId("browser-flash-routine-confirm");
    return !!(box && box.checked);
  }
  if (mode === "reenrol") {
    const box = byId("browser-flash-reenrol-confirm");
    return !!(box && box.checked);
  }
  return true;
}

function setBoardControlsBusy(busy) {
  boardBusy = busy;
  for (const id of ["browser-flash-connect", "browser-flash-retry", "browser-flash-routine-confirm", "browser-flash-reenrol-confirm"]) {
    const el = byId(id);
    if (el) {
      el.disabled = busy;
    }
  }
  for (const input of document.querySelectorAll('input[name="browser-flash-mode"]')) {
    input.disabled = busy;
  }
  updateWriteButton();
}

async function callFlash(name, ...args) {
  const raw = await window.leafLabBrowserFlash[name](...args);
  return JSON.parse(raw);
}

let activeDeviceID = "";
let guardState = null;
let checkInTimer = null;
let checkInGeneration = 0;

function stopCheckInPolling() {
  checkInGeneration++;
  if (checkInTimer !== null) {
    clearTimeout(checkInTimer);
    checkInTimer = null;
  }
}

function renderReturnState(state) {
  if (!state) {
    return;
  }
  setText("browser-flash-return-message", state.message || "");
  const steps = byId("browser-flash-return-steps");
  if (steps) {
    steps.textContent = "";
    for (const step of state.next_steps || []) {
      const li = document.createElement("li");
      li.textContent = step;
      steps.appendChild(li);
    }
  }
  let variant = "info";
  if (state.state === "connected") {
    variant = "success";
  } else if (state.state === "timeout") {
    variant = "warning";
  }
  setAlertStyle("browser-flash-return-alert", variant);
  show("browser-flash-return");
}

async function pollCheckIn(deviceID, flashedBuild, sinceSeconds, generation) {
  if (generation !== checkInGeneration) {
    return;
  }
  let state = null;
  try {
    const query =
      `device_id=${encodeURIComponent(deviceID)}&since=${sinceSeconds}&flashed_build=${flashedBuild}`;
    const response = await fetch(`/flash/checkin?${query}`, {
      cache: "no-store",
      headers: { Accept: "application/json" },
    });
    if (response.ok) {
      state = await response.json();
    }
  } catch (err) {
    state = null;
  }
  if (generation !== checkInGeneration) {
    return;
  }
  if (state) {
    renderReturnState(state);
    if (state.state === "connected" || state.state === "timeout") {
      hideActivity();
      checkInTimer = null;
      return;
    }
  }
  showStepActivity("check_in");
  checkInTimer = setTimeout(() => {
    pollCheckIn(deviceID, flashedBuild, sinceSeconds, generation);
  }, 5000);
}

function startCheckInPolling(deviceID, flashedBuild, sinceSeconds) {
  stopCheckInPolling();
  const generation = checkInGeneration;
  pollCheckIn(deviceID, flashedBuild, sinceSeconds, generation);
}

// Every reason that must keep the page open (a sticker password not yet
// confirmed, a write in progress) registers here; one listener warns while any is set.
const leaveGuardReasons = new Set();

function setLeaveGuard(reason, on) {
  if (on) {
    leaveGuardReasons.add(reason);
  } else {
    leaveGuardReasons.delete(reason);
  }
}

window.addEventListener("beforeunload", (event) => {
  if (leaveGuardReasons.size === 0) {
    return;
  }
  event.preventDefault();
  event.returnValue = "";
});

// pendingSticker keeps a shown sticker password on screen through errors,
// retries and reconnects of the same board until the owner confirms it or a different board connects.
let pendingSticker = null;

function rememberSticker(deviceID, password) {
  if (!password) {
    return;
  }
  if (pendingSticker && pendingSticker.deviceID === deviceID && pendingSticker.password === password) {
    return;
  }
  pendingSticker = { deviceID: deviceID || "", password };
}

function stickerStatus(text) {
  setText("browser-flash-sticker-status", text);
}

function updateStickerDone() {
  const box = byId("browser-flash-sticker-recorded");
  const button = byId("browser-flash-sticker-done");
  if (button) {
    button.disabled = !pendingSticker || !(box && box.checked);
  }
}

function renderStickerPanel() {
  if (!pendingSticker) {
    hide("browser-flash-sticker-password");
    setText("browser-flash-sticker-password-value", "");
    setText("browser-flash-sticker-board", "");
    const box = byId("browser-flash-sticker-recorded");
    if (box) {
      box.checked = false;
    }
    setLeaveGuard("sticker", false);
    updateStickerDone();
    return;
  }
  setText("browser-flash-sticker-password-value", pendingSticker.password);
  const board = pendingSticker.deviceID
    ? `Board ${pendingSticker.deviceID}. Its hotspot name is the same as its device ID.`
    : "This board's hotspot name is the same as its device ID.";
  setText("browser-flash-sticker-board", board);
  show("browser-flash-sticker-password");
  setLeaveGuard("sticker", true);
  updateStickerDone();
}

// forgetSticker drops the pending password: the owner confirmed it, or a different board connected.
function forgetSticker() {
  pendingSticker = null;
  stickerStatus("");
  renderStickerPanel();
}

// renderStickerView shows the stored sticker password, or the reason it is withheld
// when nothing is pending for this board.
function renderStickerView(view) {
  hide("browser-flash-sticker-withheld");
  if (!view || view.state !== "sticker") {
    return;
  }
  if (view.shown && view.sticker_password) {
    rememberSticker(view.device_id || activeDeviceID, view.sticker_password);
    renderStickerPanel();
    return;
  }
  if (pendingSticker) {
    renderStickerPanel();
    return;
  }
  setText("browser-flash-sticker-withheld-message", view.message || "");
  setText("browser-flash-sticker-withheld-try", view.what_to_try || "");
  show("browser-flash-sticker-withheld");
}

function showStickerPassword(state) {
  if (state && state.sticker_password_available && state.sticker_password) {
    rememberSticker(state.device_id || activeDeviceID, state.sticker_password);
    renderStickerPanel();
  }
}

async function copyStickerPassword() {
  if (!pendingSticker) {
    return;
  }
  try {
    if (!navigator.clipboard || typeof navigator.clipboard.writeText !== "function") {
      throw new Error("no clipboard");
    }
    await navigator.clipboard.writeText(pendingSticker.password);
    stickerStatus("Copied to the clipboard.");
  } catch (err) {
    stickerStatus("Your browser would not copy it. Select the password above and copy it by hand.");
  }
}

async function downloadStickerFile() {
  if (!pendingSticker) {
    return;
  }
  try {
    const file = await callFlash("stickerFile", pendingSticker.deviceID, pendingSticker.password);
    if (file.state !== "sticker_file") {
      throw new Error(file.message || "Could not build the sticker file.");
    }
    const url = URL.createObjectURL(new Blob([file.content], { type: "text/plain" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = file.name;
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    stickerStatus(`Download started: ${file.name}.`);
  } catch (err) {
    stickerStatus(`Could not save the file. ${err && err.message ? err.message : ""}`.trim());
  }
}

function confirmStickerRecorded() {
  if (pendingSticker) {
    forgetSticker();
  }
}

function fieldValue(id) {
  const el = byId(id);
  return el && typeof el.value === "string" ? el.value : "";
}

function optionalSetting(valueId, clearId) {
  const clear = byId(clearId);
  return { value: fieldValue(valueId), clear: !!(clear && clear.checked) };
}

// provisioningPayload keeps Wi-Fi and overrides in page memory and passes
// them only to the wasm/serial path, never to a request, form post or URL.
function provisioningPayload() {
  return {
    wifi_ssid: fieldValue("browser-flash-wifi-ssid"),
    wifi_password: fieldValue("browser-flash-wifi-password"),
    overrides: {
      api_host: optionalSetting("browser-flash-api-host", "browser-flash-clear-api-host"),
      mqtt_host: optionalSetting("browser-flash-mqtt-host", "browser-flash-clear-mqtt-host"),
      mqtt_port: optionalSetting("browser-flash-mqtt-port", "browser-flash-clear-mqtt-port"),
      mqtt_tls: optionalSetting("browser-flash-mqtt-tls", "browser-flash-clear-mqtt-tls"),
      dev_ota: optionalSetting("browser-flash-dev-ota", "browser-flash-clear-dev-ota"),
    },
  };
}

function currentMode() {
  const checked = document.querySelector('input[name="browser-flash-mode"]:checked');
  return checked ? checked.value : "";
}

function updateWriteButton() {
  const button = byId("browser-flash-write");
  if (button) {
    button.disabled = boardBusy || !writeConfirmed();
  }
}

function updateWiFiRequired() {
  const mode = currentMode();
  const hasStoredWifi = !!(guardState && guardState.has_stored_wifi);
  const required = !hasStoredWifi || mode === "reenrol";
  for (const id of ["browser-flash-wifi-ssid", "browser-flash-wifi-password"]) {
    const field = byId(id);
    if (field) {
      field.required = required;
    }
  }
}

function updateModeUI() {
  const mode = currentMode();
  const routinePanel = byId("browser-flash-routine-confirmation");
  const reenrolPanel = byId("browser-flash-reenrol-confirmation");
  if (routinePanel) {
    routinePanel.hidden = mode !== "routine";
  }
  if (reenrolPanel) {
    reenrolPanel.hidden = mode !== "reenrol";
  }
  updateWiFiRequired();
  updateWriteButton();
}

function setMode(mode) {
  for (const input of document.querySelectorAll('input[name="browser-flash-mode"]')) {
    input.checked = input.value === mode;
  }
  updateModeUI();
}

function renderGuardState(state) {
  showStickerPassword(state);
  if (!state) {
    renderError("The flash tool returned no guard result.");
    return;
  }
  if (state.state === "guard_refused") {
    guardState = state;
    hide("browser-flash-mode-panel");
    hide("browser-flash-error");
    setText("browser-flash-guard-refusal-message", state.message || "");
    show("browser-flash-guard-refused");
    return;
  }
  if (state.state === "error") {
    renderError(state.message || "Something went wrong.");
    return;
  }
  if (state.state !== "guard_allowed") {
    renderError("The flash tool returned an unexpected state.");
    return;
  }
  guardState = state;
  hide("browser-flash-guard-refused");
  hide("browser-flash-write-failure");
  hide("browser-flash-error");
  show("browser-flash-mode-panel");

  const boardName = state.display_name || state.device_id || "";
  setText("browser-flash-routine-board-name", boardName);
  setText("browser-flash-reenrol-board-name", boardName);
  const routine = state.routine_confirmation || {};
  const reenrol = state.reenrol_confirmation || {};
  setText("browser-flash-routine-statement", routine.statement || "");
  setText("browser-flash-reenrol-statement", reenrol.statement || "");

  const routineInput = byId("browser-flash-mode-routine");
  const newBoardInput = byId("browser-flash-mode-new-board");
  if (routineInput && routineInput.closest("label")) {
    routineInput.closest("label").hidden = !state.existing;
  }
  if (newBoardInput && newBoardInput.closest("label")) {
    newBoardInput.closest("label").hidden = state.existing;
  }

  const routineBox = byId("browser-flash-routine-confirm");
  if (routineBox) {
    routineBox.checked = false;
  }
  const reenrolBox = byId("browser-flash-reenrol-confirm");
  if (reenrolBox) {
    reenrolBox.checked = false;
  }

  const defaultMode = state.default_mode || (state.existing ? "routine" : "new-board");
  setMode(defaultMode);
}

function renderWriteResult(state) {
  showStickerPassword(state);
  if (!state) {
    renderError("The flash tool returned no write result.");
    return;
  }
  if (state.state === "guard_refused") {
    renderGuardState(state);
    return;
  }
  if (state.state === "written") {
    hide("browser-flash-write-failure");
    hide("browser-flash-error");
    setAlertStyle("browser-flash-release-alert", "success");
    setBadge("browser-flash-badge", "Written and verified", "success");
    setText("browser-flash-message", state.message || "The board was written and verified.");
    show("browser-flash-release");
    return;
  }
  if (state.state === "failed") {
    hide("browser-flash-mode-panel");
    hide("browser-flash-error");
    const message = state.message || "The flash did not finish, so the board may not run.";
    setText("browser-flash-write-failure-message", state.detail ? `${message} Details: ${state.detail}` : message);
    show("browser-flash-write-failure");
    return;
  }
  if (state.state === "error") {
    renderError(state.message || "Something went wrong.");
    return;
  }
  renderError("The flash tool returned an unexpected state.");
}

async function handleWrite() {
  stopCheckInPolling();
  hide("browser-flash-write-failure");
  hide("browser-flash-return");
  hide("browser-flash-error");
  const mode = currentMode();
  const confirmed = writeConfirmed();
  writeInProgress = true;
  setLeaveGuard("write", true);
  setBoardControlsBusy(true);
  showActivity({ text: "Starting the flash", warn: true });
  try {
    const result = await callFlash("write", { mode, confirmed, ...provisioningPayload() }, onFlowProgress);
    writeInProgress = false;
    setLeaveGuard("write", false);
    renderWriteResult(result);
    if (result && result.state === "written") {
      hide("browser-flash-mode-panel");
      showStepActivity("restart");
      try {
        await SerialFlasher.release();
      } catch (err) {
        setText("browser-flash-message", `${result.message} Unplug the board and plug it back in to restart it.`);
      }
      if (result.device_id && result.build_number) {
        startCheckInPolling(result.device_id, result.build_number, Math.floor(Date.now() / 1000));
      }
    }
  } catch (err) {
    renderError(err && err.message ? err.message : "The flash failed.");
  } finally {
    writeInProgress = false;
    setLeaveGuard("write", false);
    hideActivity();
    setBoardControlsBusy(false);
  }
}

async function handleRetry() {
  stopCheckInPolling();
  hide("browser-flash-write-failure");
  hide("browser-flash-return");
  hide("browser-flash-error");
  setBoardControlsBusy(true);
  showStepActivity("check_board");
  try {
    const guard = await callFlash("guard", onFlowProgress);
    renderGuardState(guard);
  } catch (err) {
    renderError(err && err.message ? err.message : "Could not check the board again.");
  } finally {
    hideActivity();
    setBoardControlsBusy(false);
  }
}

async function handleConnect() {
  stopCheckInPolling();
  hide("browser-flash-return");
  hide("browser-flash-port-error");
  hide("browser-flash-error");
  hide("browser-flash-release");
  hide("browser-flash-mode-panel");
  hide("browser-flash-guard-refused");
  hide("browser-flash-write-failure");
  const label = byId("browser-flash-connect-label");
  if (label) {
    label.textContent = "Connecting…";
  }
  setBoardControlsBusy(true);
  // No spinner while the owner picks the port; the connect step shows one.
  showActivity({ text: "Choose your board in the browser's port pop-up.", spinning: false });
  try {
    // Call connect() before awaiting anything so requestPort() stays inside
    // the click's user gesture.
    const connectPromise = SerialFlasher.connect();
    const wasmPromise = boot();
    try {
      await connectPromise;
    } catch (err) {
      renderPortFailure(err && err.message ? err.message : "");
      return;
    }
    try {
      await wasmPromise;
    } catch (err) {
      renderError(err && err.message ? err.message : "Could not load the flash tool.");
      return;
    }
    const preview = await callFlash("preview", onFlowProgress);
    if (pendingSticker && preview.device_id && pendingSticker.deviceID !== preview.device_id) {
      forgetSticker();
    }
    if (preview.device_id) {
      activeDeviceID = preview.device_id;
    }
    renderState(preview);
    renderStickerView(await callFlash("sticker"));
    if (preview.state === "preview") {
      const verified = await callFlash("download", onFlowProgress);
      renderState(verified);
      const guard = await callFlash("guard", onFlowProgress);
      renderGuardState(guard);
    }
  } catch (err) {
    renderPortFailure(err && err.message ? err.message : "");
  } finally {
    hideActivity();
    setBoardControlsBusy(false);
    if (label) {
      label.textContent = "Connect board";
    }
  }
}

function init() {
  hide("browser-flash-checking");
  if (typeof navigator === "undefined" || !("serial" in navigator) || typeof navigator.serial.requestPort !== "function") {
    show("browser-flash-unsupported");
    return;
  }
  show("browser-flash-connect-panel");
  const button = byId("browser-flash-connect");
  if (button) {
    button.addEventListener("click", handleConnect);
  }
  for (const input of document.querySelectorAll('input[name="browser-flash-mode"]')) {
    input.addEventListener("change", updateModeUI);
  }
  for (const id of ["browser-flash-routine-confirm", "browser-flash-reenrol-confirm"]) {
    const box = byId(id);
    if (box) {
      box.addEventListener("change", updateWriteButton);
    }
  }
  const writeButton = byId("browser-flash-write");
  if (writeButton) {
    writeButton.addEventListener("click", handleWrite);
  }
  const copyButton = byId("browser-flash-sticker-copy");
  if (copyButton) {
    copyButton.addEventListener("click", copyStickerPassword);
  }
  const downloadButton = byId("browser-flash-sticker-download");
  if (downloadButton) {
    downloadButton.addEventListener("click", downloadStickerFile);
  }
  const recordedBox = byId("browser-flash-sticker-recorded");
  if (recordedBox) {
    recordedBox.addEventListener("change", updateStickerDone);
  }
  const doneButton = byId("browser-flash-sticker-done");
  if (doneButton) {
    doneButton.addEventListener("click", confirmStickerRecorded);
  }
  const retryButton = byId("browser-flash-retry");
  if (retryButton) {
    retryButton.addEventListener("click", handleRetry);
  }
  if (typeof WebAssembly !== "undefined" && typeof Go !== "undefined") {
    boot().catch(() => {});
  }
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", init);
} else {
  init();
}
