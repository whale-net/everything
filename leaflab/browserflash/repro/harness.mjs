// Headless-Chrome repro for abandoned flash attempts. Serves the real wasm
// flow and browser_flash.js, swaps in fake_esptool.mjs for the esptool bundle,
// and drives the page over the DevTools protocol. Run through run_repro.sh.
//
// Usage: node harness.mjs <scenario>
//   stall-retry        enrolment response delayed past the stall limit; Try again
//                      connects; the late response must issue no board call.
//   reenrol-swap       re-enrol on board A, board A unplugged, board B plugged for
//                      Try again; the late response must not erase or write B.
//   normal             no stall: a plain flash must write, verify and restart, with the
//                      withheld notice hidden under the shown password and no Try again.
//   stall-then-flash   stall, Try again, then flash; only the first enrolment
//                      response is late, and the late one must issue no board call.
//   release-502        release lookup returns 502 on connect; a failed outcome names
//                      the download step, no board check runs, Try again recovers.
//   part-502           part download returns 502 on connect; same ending as release-502.
//   enrol-502          enrolment code returns 502 on Flash; a failed outcome names the
//                      enrolment step, nothing is written, Try again then flashes.
//   connect-network    connect throws NetworkError "Failed to open serial port."; the
//                      port remedies and a failed outcome show with Try again enabled.
//   connect-not-found  connect throws NotFoundError; same checks as connect-network.
//   reenrol-erase-fail an owned board shows its old sticker password; a re-enrol erases
//                      the board and its write then fails. The old password must leave
//                      the page, and after a reconnect the withheld reason must show.
//   settings-error     Wi-Fi network name left empty on Flash; the form stays visible with
//                      a refused outcome naming the field and no Try again, nothing is
//                      written, and a corrected second Flash click writes and verifies.
//   long-wifi-password  a 5000-character Wi-Fi password on Flash; the form stays, the password
//                      field is named as too long, no enrolment code is requested, nothing is erased or written.
//   incompatible-release  release listing refuses the board's chip; a refused outcome names
//                      the release step, gives a plain reason, shows no Try again, and writes nothing.
//   reenrol-twice      enrol board A, re-enrol it without reload: the second sticker password
//                      differs and the board holds it; reconnect and a routine re-flash leave it
//                      unchanged; a failed new-board write on board B then retry reuses its identity.
//   verify-readback    a new-board flash writes, then the app read-back differs; the write-failure panel
//                      names the verify step and a plain reason, and says not to unplug.
//   reenrol-erase-throw  a re-enrol whose whole-board erase throws; the panel names the erase step,
//                      and no write reaches the board.

import http from "node:http";
import { spawn } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { createHash } from "node:crypto";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const scenario = process.argv[2];
const WASM_PATH = process.env.BROWSERFLASH_WASM;
const WASM_EXEC_PATH = process.env.WASM_EXEC_JS;
const ADAPTER_PATH = process.env.ADAPTER_JS;
const CHROME = process.env.CHROME_BIN || "/usr/bin/google-chrome";
const LATE_MS = Number(process.env.REPRO_LATE_MS || 45000);
const SCENARIOS = ["stall-retry", "reenrol-swap", "normal", "stall-then-flash", "release-502", "part-502", "enrol-502", "connect-network", "connect-not-found", "reenrol-erase-fail", "settings-error", "long-wifi-password", "incompatible-release", "reenrol-twice", "verify-readback", "reenrol-erase-throw"];

if (!SCENARIOS.includes(scenario) || !WASM_PATH || !WASM_EXEC_PATH || !ADAPTER_PATH) {
  console.error(`usage: BROWSERFLASH_WASM, WASM_EXEC_JS and ADAPTER_JS must be set; scenario is one of ${SCENARIOS.join(", ")}`);
  process.exit(2);
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// ---- release parts served by /flash/release and /flash/part -----------------
function prng(seed) {
  let s = seed >>> 0;
  return () => {
    s = (Math.imul(s, 1664525) + 1013904223) >>> 0;
    return s >>> 24;
  };
}
const RELEASE_ID = 7;
const RELEASE_PARTS = [
  ["bootloader", 0x1000, 0x2000],
  ["partitions", 0x8000, 0xc00],
  ["otadata", 0xe000, 0x2000],
  ["app", 0x10000, 0x40000],
].map(([name, offset, size], i) => {
  const rnd = prng(i + 7);
  const data = Buffer.alloc(size);
  for (let j = 0; j < size; j++) {
    data[j] = rnd();
  }
  return { name, offset, size, data, sha256: createHash("sha256").update(data).digest("hex") };
});

function fnvHex(bytes) {
  let h = 0x811c9dc5;
  for (let i = 0; i < bytes.length; i++) {
    h ^= bytes[i];
    h = Math.imul(h, 16777619) >>> 0;
  }
  return h.toString(16);
}

// ---- server state ------------------------------------------------------------
const BOARD_CHECKS = {
  unknown: { known: false, ownership: "BROWSER_FLASH_BOARD_OWNERSHIP_UNOWNED", display_name: "", has_current_owner_and_valid_credential: false },
  caller: { known: true, ownership: "BROWSER_FLASH_BOARD_OWNERSHIP_CALLER", display_name: "Harness board", has_current_owner_and_valid_credential: true },
};
const cfg = { boardCheck: BOARD_CHECKS.unknown, delayMs: 0, delayOnlyFirst: false, enrolRequests: 0, incompatible: false, fail: { release: false, part: false, enrol: false } };

let cdp = null;
const pageLog = (op) => cdp && cdp.eval(`window.__fake.log.push({op: ${JSON.stringify(op)}, t: performance.now()})`).catch(() => {});

const staticFiles = {
  "/flash/assets/wasm_exec.js": [readFileSync(WASM_EXEC_PATH), "text/javascript; charset=utf-8"],
  "/flash/assets/browser_flash.js": [readFileSync(ADAPTER_PATH), "text/javascript; charset=utf-8"],
  "/flash/assets/esptool-js.bundle.js": [readFileSync(join(HERE, "fake_esptool.mjs")), "text/javascript; charset=utf-8"],
  "/flash/assets/browserflash.wasm": [readFileSync(WASM_PATH), "application/wasm"],
};
const PAGE_HTML = readFileSync(join(HERE, "page.html"));
const PAGE_INIT = readFileSync(join(HERE, "fake_page_init.js"), "utf8");

function sendJSON(res, status, obj) {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(obj));
}

function badGateway(res) {
  res.writeHead(502, { "Content-Type": "text/plain; charset=utf-8" });
  res.end("502 Bad Gateway");
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url, "http://127.0.0.1");
  const p = url.pathname;
  if (req.method === "GET" && p === "/flash") {
    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
    return res.end(PAGE_HTML);
  }
  if (req.method === "GET" && staticFiles[p]) {
    const [body, type] = staticFiles[p];
    res.writeHead(200, { "Content-Type": type });
    return res.end(body);
  }
  if (req.method === "GET" && p === "/flash/board") {
    return sendJSON(res, 200, cfg.boardCheck);
  }
  if (req.method === "GET" && p === "/flash/release") {
    if (cfg.fail.release) return badGateway(res);
    return sendJSON(res, 200, {
      build_number: 42,
      release_id: RELEASE_ID,
      parts: RELEASE_PARTS.map(({ name, offset, size, sha256 }) => ({ name, offset, size, sha256 })),
      refusal_reason: cfg.incompatible ? "incompatible_chip" : "",
    });
  }
  if (req.method === "GET" && p === "/flash/part") {
    if (cfg.fail.part) return badGateway(res);
    const part = RELEASE_PARTS.find((x) => x.name === url.searchParams.get("part_name"));
    if (!part || url.searchParams.get("release_id") !== String(RELEASE_ID)) {
      res.writeHead(404);
      return res.end();
    }
    res.writeHead(200, { "Content-Type": "application/octet-stream" });
    return res.end(part.data);
  }
  if (req.method === "GET" && p === "/flash/checkin") {
    return sendJSON(res, 200, { state: "waiting", message: "Waiting for the board.", next_steps: [] });
  }
  if (req.method === "POST" && p === "/flash/enrolment-code") {
    cfg.enrolRequests++;
    if (cfg.fail.enrol) return badGateway(res);
    const n = cfg.enrolRequests;
    const body = JSON.stringify({ code: "ABC123", expires_at: new Date(Date.now() + 600000).toISOString() });
    const delay = cfg.delayOnlyFirst ? (n === 1 ? cfg.delayMs : 0) : cfg.delayMs;
    pageLog(`MARK enrolment-request-received #${n} delay=${delay}`);
    if (delay <= 0) {
      res.writeHead(200, { "Content-Type": "application/json" });
      return res.end(body);
    }
    setTimeout(() => {
      pageLog(`MARK late-enrolment-response-delivered #${n}`);
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(body);
    }, delay);
    return;
  }
  res.writeHead(404);
  res.end();
});

// ---- Chrome and DevTools protocol ----------------------------------------------
async function connectChrome(port, userDir) {
  const chrome = spawn(CHROME, [
    "--headless=new", "--no-sandbox", "--disable-gpu", "--no-first-run",
    "--disable-extensions", `--remote-debugging-port=${port}`, `--user-data-dir=${userDir}`, "about:blank",
  ], { stdio: "ignore" });
  let target = null;
  for (let i = 0; i < 100 && !target; i++) {
    await sleep(200);
    try {
      const resp = await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: "PUT" });
      target = await resp.json();
    } catch (_) {
      target = null;
    }
  }
  if (!target) {
    chrome.kill();
    throw new Error("Chrome did not open a DevTools target");
  }
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    ws.onopen = resolve;
    ws.onerror = () => reject(new Error("DevTools socket failed"));
  });
  let nextID = 0;
  const pending = new Map();
  ws.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) {
      const { resolve, reject } = pending.get(m.id);
      pending.delete(m.id);
      if (m.error) reject(new Error(JSON.stringify(m.error)));
      else resolve(m.result);
    }
  };
  const send = (method, params = {}) =>
    new Promise((resolve, reject) => {
      const id = ++nextID;
      pending.set(id, { resolve, reject });
      ws.send(JSON.stringify({ id, method, params }));
    });
  const eval_ = async (expression) => {
    const r = await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) {
      throw new Error(`page eval failed: ${r.exceptionDetails.exception?.description || r.exceptionDetails.text}`);
    }
    return r.result.value;
  };
  return { chrome, ws, send, eval: eval_ };
}

// ---- page helpers ----------------------------------------------------------------
const id = (s) => JSON.stringify(s);
const shown = (s) => `(()=>{const e=document.getElementById(${id(s)}); return !!e && !e.hidden;})()`;
// visible uses layout, not the hidden attribute, so a .btn that overrides hidden still counts as shown.
const visible = (s) => `(()=>{const e=document.getElementById(${id(s)}); return !!e && e.offsetParent !== null;})()`;
const enabled = (s) => `(()=>{const e=document.getElementById(${id(s)}); return !!e && !e.disabled;})()`;
const badge = `((document.getElementById('browser-flash-badge')||{}).textContent||'')`;

async function waitFor(expr, timeoutMs, label) {
  const end = Date.now() + timeoutMs;
  while (Date.now() < end) {
    if (await cdp.eval(`!!(${expr})`)) return;
    await sleep(200);
  }
  throw new Error(`timed out after ${timeoutMs}ms waiting for ${label}`);
}

async function click(elID) {
  await cdp.eval(`document.getElementById(${id(elID)}).click()`);
}
async function pickMode(value) {
  await cdp.eval(`(()=>{const e=document.getElementById(${id(`browser-flash-mode-${value}`)}); e.checked=true; e.dispatchEvent(new Event('change',{bubbles:true}));})()`);
}
async function tick(elID) {
  await cdp.eval(`(()=>{const e=document.getElementById(${id(elID)}); e.checked=true; e.dispatchEvent(new Event('change',{bubbles:true}));})()`);
}
async function fill(elID, value) {
  await cdp.eval(`(()=>{const e=document.getElementById(${id(elID)}); e.value=${id(value)}; e.dispatchEvent(new Event('input',{bubbles:true})); e.dispatchEvent(new Event('change',{bubbles:true}));})()`);
}
async function plug(name, check) {
  cfg.boardCheck = BOARD_CHECKS[check];
  await cdp.eval(`window.__fake.plugged = window.__fake.boards[${id(name)}]`);
}
async function flashHash(name) {
  return cdp.eval(`(()=>{const f=window.__fake.boards[${id(name)}].flash; let h=0x811c9dc5; for(let i=0;i<f.length;i++){h^=f[i]; h=Math.imul(h,16777619)>>>0;} return h.toString(16);})()`);
}
async function flashBytesHash(name, offset, length) {
  return cdp.eval(`(()=>{const f=window.__fake.boards[${id(name)}].flash.subarray(${offset}, ${offset + length}); let h=0x811c9dc5; for(let i=0;i<f.length;i++){h^=f[i]; h=Math.imul(h,16777619)>>>0;} return h.toString(16);})()`);
}
async function fullLog() {
  return cdp.eval("window.__fake.log");
}

const CALL_OPS = (e) => !e.op.startsWith("MARK") && !e.op.startsWith("HARNESS") && e.op !== "ABANDON";
const MUTATING = (e) => e.op === "writeFlash" || e.op === "writeFlash.failed" || e.op === "eraseFlash";

function ops(entries) {
  const out = {};
  for (const e of entries) out[e.op + (e.board ? `@${e.board}` : "")] = (out[e.op + (e.board ? `@${e.board}` : "")] || 0) + 1;
  return out;
}

// ---- scenarios -------------------------------------------------------------------
const results = [];
function check(label, ok, detail) {
  results.push({ label, ok, detail });
  console.log(`${ok ? "PASS" : "FAIL"}  ${label}${detail ? `  (${detail})` : ""}`);
}

async function enterFormAndWrite(mode) {
  if (mode) await pickMode(mode);
  if (mode === "reenrol") await tick("browser-flash-reenrol-confirm");
  if (mode === "routine") await tick("browser-flash-routine-confirm");
  await fill("browser-flash-wifi-ssid", "HarnessNet");
  await fill("browser-flash-wifi-password", "harness-pass-123");
  await waitFor(enabled("browser-flash-write"), 10000, "the Flash button to enable");
  await click("browser-flash-write");
}

async function connectBoard() {
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after connect");
}

// waitForStall returns once the page shows the stalled outcome with Try again enabled.
async function waitForStall() {
  await waitFor(`${visible("browser-flash-outcome-retry")} && !document.getElementById('browser-flash-outcome-retry').disabled`, LATE_MS, "the stalled outcome");
  await waitFor(`window.__fake.log.some(e=>e.op==='ABANDON')`, 5000, "the abandon marker");
}

async function snapshotAfterAbandon() {
  const log = await fullLog();
  const ab = log.findIndex((e) => e.op === "ABANDON");
  return { log, ab };
}

async function runStallRetry() {
  cfg.delayMs = LATE_MS;
  cfg.delayOnlyFirst = false;
  await plug("A", "unknown");
  await connectBoard();
  await enterFormAndWrite("new-board");
  await waitForStall();
  const hashAtAbandon = await flashHash("A");
  await sleep(2000);
  let { log, ab } = await snapshotAfterAbandon();
  const quietWindow = log.slice(ab + 1).filter(CALL_OPS);
  check("no adapter call between abandonment and Try again", quietWindow.length === 0, `calls=${quietWindow.length}`);

  await cdp.eval("window.__fake.log.push({op:'HARNESS retry-pressed'})");
  await click("browser-flash-outcome-retry");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after Try again");
  await waitFor(`window.__fake.log.some(e=>e.op.startsWith('MARK late-enrolment-response-delivered'))`, LATE_MS + 10000, "the late enrolment response");
  await sleep(3000);
  ({ log, ab } = await snapshotAfterAbandon());
  const lateIdx = log.findIndex((e) => e.op.startsWith("MARK late-enrolment-response-delivered"));
  const afterLate = log.slice(lateIdx + 1).filter(CALL_OPS);
  const mutatingAfterAbandon = log.slice(ab + 1).filter((e) => CALL_OPS(e) && MUTATING(e));
  check("no erase or write after abandonment, including after the late response", mutatingAfterAbandon.length === 0, `erase/write calls=${mutatingAfterAbandon.length}`);
  check("no adapter call after the late response", afterLate.length === 0, `calls=${afterLate.length} ops=${JSON.stringify(ops(afterLate))}`);
  check("board A unchanged by the abandoned attempt", (await flashHash("A")) === hashAtAbandon);
  console.log(`info  adapter calls after abandonment, by op: ${JSON.stringify(ops(log.slice(ab + 1).filter(CALL_OPS)))}`);
}

async function runReenrolSwap() {
  cfg.delayMs = LATE_MS;
  cfg.delayOnlyFirst = false;
  await plug("A", "caller");
  await connectBoard();
  await enterFormAndWrite("reenrol");
  await waitForStall();
  const aAtAbandon = await flashHash("A");
  const bBefore = await flashHash("B");
  await plug("B", "unknown");
  await sleep(2000);
  let { log, ab } = await snapshotAfterAbandon();
  check("no adapter call between abandonment and board B being plugged", log.slice(ab + 1).filter(CALL_OPS).length === 0, `calls=${log.slice(ab + 1).filter(CALL_OPS).length}`);

  await cdp.eval("window.__fake.log.push({op:'HARNESS retry-pressed'})");
  await click("browser-flash-outcome-retry");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel for board B");
  await waitFor(`window.__fake.log.some(e=>e.op.startsWith('MARK late-enrolment-response-delivered'))`, LATE_MS + 10000, "the late enrolment response");
  await sleep(3000);
  ({ log, ab } = await snapshotAfterAbandon());
  const bAfterCalls = log.slice(ab + 1).filter((e) => CALL_OPS(e) && e.board === "B" && MUTATING(e));
  check("board B not erased or written after abandonment", bAfterCalls.length === 0, `erase/write calls on B=${bAfterCalls.length}`);
  check("board B flash hash unchanged", (await flashHash("B")) === bBefore);
  check("board A flash hash unchanged", (await flashHash("A")) === aAtAbandon);
  const lateIdx = log.findIndex((e) => e.op.startsWith("MARK late-enrolment-response-delivered"));
  const afterLate = log.slice(lateIdx + 1).filter(CALL_OPS);
  check("no adapter call after the late response", afterLate.length === 0, `calls=${afterLate.length} ops=${JSON.stringify(ops(afterLate))}`);
}

// runReenrolEraseFail: board A is flashed new, its password is confirmed and cleared,
// then an owned connect shows it again. A re-enrol erases the board and its write fails.
// The old password must be gone from the page, and a reconnect of the now identity-less
// board must show the withheld reason.
async function runReenrolEraseFail() {
  const panelPassword = `(document.getElementById('browser-flash-sticker-password-value')||{}).textContent||''`;
  const pageHasPassword = (pw) => `document.body.innerText.includes(${id(pw)})`;
  cfg.delayMs = 0;
  await plug("A", "unknown");
  await connectBoard();
  await enterFormAndWrite("new-board");
  await waitFor(`${badge} === 'Written and verified'`, 90000, "the Written and verified badge");
  await waitFor(shown("browser-flash-sticker-password"), 10000, "the new sticker password panel");
  await tick("browser-flash-sticker-recorded");
  await waitFor(enabled("browser-flash-sticker-done"), 5000, "the Done button");
  await click("browser-flash-sticker-done");
  await waitFor(`!(${shown("browser-flash-sticker-password")})`, 5000, "the sticker panel to clear");

  cfg.boardCheck = BOARD_CHECKS.caller;
  await waitFor(enabled("browser-flash-connect"), 10000, "the Connect button");
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-sticker-password"), 60000, "the owned board's stored password");
  const oldPassword = await cdp.eval(panelPassword);
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel for the owned board");
  check("an owned board connect shows its stored password", oldPassword.length > 0, `length=${oldPassword.length}`);

  await cdp.eval("window.__fake.failWrites = true");
  await enterFormAndWrite("reenrol");
  await waitFor(`${shown("browser-flash-outcome")} || ${shown("browser-flash-write-failure")}`, 90000, "the failed outcome");
  await sleep(1000);
  let log = await fullLog();
  check("the re-enrol erased board A", log.some((e) => e.op === "eraseFlash" && e.board === "A"));
  if (await cdp.eval(shown("browser-flash-write-failure"))) {
    const wf = await cdp.eval(`(document.getElementById('browser-flash-write-failure-message')||{}).textContent||''`);
    check("the write-failure panel names its button, not Try again", /Repeat the whole flash/.test(wf) && !/Try again|Retry|Details:|browserflash:/.test(wf), `message=${JSON.stringify(wf)}`);
  }
  check("the old password is off the page after the erase and failed write",
    !(await cdp.eval(shown("browser-flash-sticker-password"))) && !(await cdp.eval(pageHasPassword(oldPassword))));

  await cdp.eval("window.__fake.failWrites = false");
  await waitFor(enabled("browser-flash-connect"), 10000, "the Connect button after the failure");
  await cdp.eval("window.__fake.log.push({op:'HARNESS reconnect'})");
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-sticker-withheld"), 60000, "the withheld sticker notice after reconnect");
  const withheld = await cdp.eval(`(document.getElementById('browser-flash-sticker-withheld-message')||{}).textContent||''`);
  check("after reconnect the withheld reason is visible", withheld.trim().length > 0, `message=${JSON.stringify(withheld)}`);
  check("after reconnect the old password stays off the page",
    !(await cdp.eval(shown("browser-flash-sticker-password"))) && !(await cdp.eval(pageHasPassword(oldPassword))));
}

// writeFailurePanel returns the write-failure panel's text.
const writeFailurePanel = `(document.getElementById('browser-flash-write-failure-message')||{}).textContent||''`;

// runVerifyReadback: a new-board flash writes every part, then the app read-back differs.
// The write-failure panel must name the verify step and a plain reason, with no technical text.
async function runVerifyReadback() {
  cfg.delayMs = 0;
  await plug("A", "unknown");
  await connectBoard();
  await cdp.eval("window.__fake.corruptReadAt = 0x10000");
  await enterFormAndWrite("new-board");
  await waitFor(shown("browser-flash-write-failure"), 90000, "the write-failure panel");
  await sleep(500);
  const log = await fullLog();
  const wf = await cdp.eval(writeFailurePanel);
  const writes = log.filter((e) => e.op === "writeFlash" && e.board === "A").length;
  check("the flash wrote the board before the read-back", writes >= 4, `writeFlash calls=${writes}`);
  check("the panel names the verify step", /^Failed while reading back and verifying the written parts\./.test(wf.trim()), `message=${JSON.stringify(wf)}`);
  check("the panel gives the plain reason", /did not match what was written/.test(wf), `message=${JSON.stringify(wf)}`);
  check("the panel is not safe to unplug", /Not safe to unplug/.test(wf));
  check("the panel offers repeating the whole flash", /Repeat the whole flash/.test(wf) && !/Try again|Retry/.test(wf));
  check("the panel shows no technical text", !/injected|browserflash:|0x[0-9a-f]/i.test(wf), `message=${JSON.stringify(wf)}`);
}

// runReenrolEraseThrow: an owned board is re-enrolled, and its whole-board erase throws.
// The panel must name the erase step, and no write may reach the board after the erase fails.
async function runReenrolEraseThrow() {
  cfg.delayMs = 0;
  await plug("A", "unknown");
  await connectBoard();
  await enterFormAndWrite("new-board");
  await waitFor(`${badge} === 'Written and verified'`, 90000, "the Written and verified badge");
  await waitFor(shown("browser-flash-sticker-password"), 10000, "the new sticker password panel");
  await tick("browser-flash-sticker-recorded");
  await waitFor(enabled("browser-flash-sticker-done"), 5000, "the Done button");
  await click("browser-flash-sticker-done");
  await waitFor(`!(${shown("browser-flash-sticker-password")})`, 5000, "the sticker panel to clear");

  cfg.boardCheck = BOARD_CHECKS.caller;
  await waitFor(enabled("browser-flash-connect"), 10000, "the Connect button");
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel for the owned board");

  await cdp.eval("window.__fake.failErase = true");
  const mark = (await fullLog()).length;
  await enterFormAndWrite("reenrol");
  await waitFor(shown("browser-flash-write-failure"), 90000, "the write-failure panel");
  await sleep(500);
  const log = await fullLog();
  const after = log.slice(mark);
  check("the re-enrol erase was attempted and threw", after.some((e) => e.op === "eraseFlash.failed" && e.board === "A"));
  check("no write reached the board after the erase failed", after.filter((e) => e.op === "writeFlash" || e.op === "writeFlash.failed").length === 0, `ops=${JSON.stringify(ops(after.filter(CALL_OPS)))}`);
  const wf = await cdp.eval(writeFailurePanel);
  check("the panel names the erase step", /^Failed while erasing the board\./.test(wf.trim()), `message=${JSON.stringify(wf)}`);
  check("the panel gives the plain reason", /could not be erased completely/.test(wf), `message=${JSON.stringify(wf)}`);
  check("the panel shows no technical text", !/injected|browserflash:/i.test(wf), `message=${JSON.stringify(wf)}`);
}

// ---- reenrol-twice helpers ----------------------------------------------------------
const IDENTITY_OFFSET = 0x3d0000;
const IDENTITY_SIZE = 0x20000;
const PANEL_PASSWORD = `(document.getElementById('browser-flash-sticker-password-value')||{}).textContent||''`;

// identityHash hashes the board's identity partition as it sits in the fake flash.
async function identityHash(name) {
  return cdp.eval(`(()=>{const f=window.__fake.boards[${id(name)}].flash.subarray(${IDENTITY_OFFSET}, ${IDENTITY_OFFSET + IDENTITY_SIZE}); let h=0x811c9dc5; for(let i=0;i<f.length;i++){h^=f[i]; h=Math.imul(h,16777619)>>>0;} return h.toString(16);})()`);
}

// identityHolds reports whether the board's identity partition stores the sticker password.
async function identityHolds(name, password) {
  return cdp.eval(`new TextDecoder('latin1').decode(window.__fake.boards[${id(name)}].flash.subarray(${IDENTITY_OFFSET}, ${IDENTITY_OFFSET + IDENTITY_SIZE})).includes(${id(password)})`);
}

// waitStickerShown waits for the sticker panel and returns the password it shows.
async function waitStickerShown(label) {
  await waitFor(shown("browser-flash-sticker-password"), 60000, label);
  return cdp.eval(PANEL_PASSWORD);
}

// recordSticker takes the shown password, records it, and clears the panel with Done.
async function recordSticker() {
  const pw = await waitStickerShown("the sticker password panel");
  await tick("browser-flash-sticker-recorded");
  await waitFor(enabled("browser-flash-sticker-done"), 5000, "the Done button");
  await click("browser-flash-sticker-done");
  await waitFor(`!(${shown("browser-flash-sticker-password")})`, 5000, "the sticker panel to clear");
  return pw;
}

// identityWritesOn lists the identity-partition writes to a board, failed ones included.
async function identityWritesOn(name) {
  const log = await fullLog();
  return log.filter((e) => (e.op === "writeFlash" || e.op === "writeFlash.failed") && e.board === name && e.address === IDENTITY_OFFSET);
}

async function verifyReleaseOnA() {
  for (const part of RELEASE_PARTS) {
    const want = fnvHex(part.data);
    const got = await flashBytesHash("A", part.offset, part.size);
    check(`board A holds release part ${part.name} at 0x${part.offset.toString(16)}`, got === want);
  }
}

async function runNormal() {
  cfg.delayMs = 0;
  await plug("A", "unknown");
  await connectBoard();
  await enterFormAndWrite("new-board");
  await waitFor(`${badge} === 'Written and verified'`, 90000, "the Written and verified badge");
  await sleep(1000);
  await waitFor(visible("browser-flash-sticker-password"), 10000, "the new sticker password panel");
  check("a shown sticker password hides the withheld notice", !(await cdp.eval(visible("browser-flash-sticker-withheld"))));
  check("a succeeded flash shows no Try again", !(await cdp.eval(visible("browser-flash-outcome-retry"))));
  const log = await fullLog();
  const writes = log.filter((e) => e.op === "writeFlash" && e.board === "A").length;
  const reads = log.filter((e) => e.op === "readFlash" && e.board === "A").length;
  const restarted = log.some((e) => e.op === "transport.setRTS" && e.board === "A");
  check("a normal flash writes the board", writes >= 4, `writeFlash calls=${writes}`);
  check("the verify pass reads the board back", reads > 0, `readFlash calls=${reads}`);
  check("the board is restarted after the verified write", restarted);
  await verifyReleaseOnA();
  console.log(`info  adapter calls by op: ${JSON.stringify(ops(log.filter(CALL_OPS)))}`);
}

async function runStallThenFlash() {
  cfg.delayMs = LATE_MS;
  cfg.delayOnlyFirst = true;
  await plug("A", "unknown");
  await connectBoard();
  await enterFormAndWrite("new-board");
  await waitForStall();
  await sleep(2000);
  let { log, ab } = await snapshotAfterAbandon();
  check("no adapter call between abandonment and Try again", log.slice(ab + 1).filter(CALL_OPS).length === 0);

  await cdp.eval("window.__fake.log.push({op:'HARNESS retry-pressed'})");
  await click("browser-flash-outcome-retry");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after Try again");
  await enterFormAndWrite(null);
  await waitFor(`${badge} === 'Written and verified'`, 90000, "the Written and verified badge after Try again");
  await waitFor(`window.__fake.log.some(e=>e.op.startsWith('MARK late-enrolment-response-delivered'))`, LATE_MS + 10000, "the late enrolment response");
  await sleep(3000);
  ({ log, ab } = await snapshotAfterAbandon());
  const lateIdx = log.findIndex((e) => e.op.startsWith("MARK late-enrolment-response-delivered"));
  const afterLate = log.slice(lateIdx + 1).filter(CALL_OPS);
  check("Try again then Flash writes the board", log.slice(ab + 1).filter((e) => e.op === "writeFlash" && e.board === "A").length >= 4);
  check("no adapter call after the late response of the abandoned attempt", afterLate.length === 0, `calls=${afterLate.length} ops=${JSON.stringify(ops(afterLate))}`);
  await verifyReleaseOnA();
}

// run502 breaks one upstream endpoint with a 502 and checks the page ends in a
// named, retryable failed outcome with no board write. Clearing the fault and
// pressing Try again must then reach a working state.
async function run502(kind) {
  const retryEnabled = `${visible("browser-flash-outcome-retry")} && !document.getElementById('browser-flash-outcome-retry').disabled`;
  const headline = `(document.getElementById('browser-flash-outcome-headline')||{}).textContent||''`;
  const reason = `(document.getElementById('browser-flash-outcome-reason')||{}).textContent||''`;
  const stepWant = kind === "enrol" ? /enrolment code/i : /downloading the firmware/i;
  cfg.fail[kind] = true;
  await plug("A", "unknown");
  if (kind === "enrol") {
    await connectBoard();
    await enterFormAndWrite("new-board");
  } else {
    await click("browser-flash-connect");
  }
  await waitFor(shown("browser-flash-outcome"), 60000, "the failed outcome");
  await waitFor(retryEnabled, 5000, "the Try again button");
  const h = await cdp.eval(headline);
  const r = await cdp.eval(reason);
  const log = await fullLog();
  const writes = log.filter((e) => e.op === "writeFlash" && e.board === "A").length;
  const reads = log.filter((e) => e.op === "readFlash" && e.board === "A").length;
  check("the failed outcome is shown", /^Failed/.test(h), `headline=${JSON.stringify(h)}`);
  check("the failed outcome names the step", stepWant.test(h), `headline=${JSON.stringify(h)}`);
  check("the failed outcome gives a reason", r.trim().length > 0, `reason=${JSON.stringify(r)}`);
  check("the reason has no internal text", !/browserflash:|\/flash\/|\?|HTTP/.test(r), `reason=${JSON.stringify(r)}`);
  check("the mode panel stays hidden", !(await cdp.eval(shown("browser-flash-mode-panel"))));
  check("no board write happened", writes === 0, `writeFlash calls=${writes}`);
  if (kind !== "enrol") {
    check("no guard check ran after the failed download; at most the sticker read came before it", reads <= 1, `readFlash calls=${reads}`);
  }

  cfg.fail[kind] = false;
  await cdp.eval("window.__fake.log.push({op:'HARNESS retry-pressed'})");
  await click("browser-flash-outcome-retry");
  if (kind === "enrol") {
    await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after Try again");
    await enterFormAndWrite(null);
    await waitFor(`${badge} === 'Written and verified'`, 90000, "the Written and verified badge after Try again");
    const after = await fullLog();
    check("Try again then Flash writes the board", after.filter((e) => e.op === "writeFlash" && e.board === "A").length >= 4, `adapter calls=${JSON.stringify(ops(after.filter(CALL_OPS)))}`);
  } else {
    await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after Try again");
    check("Try again reaches the mode panel", true);
  }
}

// runConnectError makes the port connect throw the named DOMException. The page
// must show the port remedies and a failed outcome with an enabled Try again and
// write nothing; Try again with the fault cleared must reach the mode panel.
async function runConnectError(errName, errMessage) {
  const retryEnabled = `${visible("browser-flash-outcome-retry")} && !document.getElementById('browser-flash-outcome-retry').disabled`;
  const headline = `(document.getElementById('browser-flash-outcome-headline')||{}).textContent||''`;
  const detail = `(document.getElementById('browser-flash-port-error-detail')||{}).textContent||''`;
  await cdp.eval(`window.__fake.connectError = ${JSON.stringify({ name: errName, message: errMessage })}`);
  await plug("A", "unknown");
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-outcome"), 60000, "the failed outcome");
  await waitFor(retryEnabled, 5000, "the Try again button");
  const h = await cdp.eval(headline);
  const d = await cdp.eval(detail);
  check(`${errName}: the port remedies panel is shown`, await cdp.eval(shown("browser-flash-port-error")));
  check(`${errName}: the remedies name the open failure`, d.includes(errMessage), `detail=${JSON.stringify(d)}`);
  check(`${errName}: the failed outcome is shown`, /^Failed/.test(h), `headline=${JSON.stringify(h)}`);
  check(`${errName}: Try again is shown and enabled`, await cdp.eval(retryEnabled));
  check(`${errName}: the mode panel stays hidden`, !(await cdp.eval(shown("browser-flash-mode-panel"))));
  const log = await fullLog();
  const mutating = log.filter((e) => CALL_OPS(e) && MUTATING(e));
  check(`${errName}: no erase or write happened`, mutating.length === 0, `erase/write calls=${mutating.length}`);

  await cdp.eval("window.__fake.connectError = null");
  await cdp.eval("window.__fake.log.push({op:'HARNESS retry-pressed'})");
  await click("browser-flash-outcome-retry");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after Try again");
  check(`${errName}: Try again reaches the mode panel`, true);
}

// runIncompatibleRelease makes the release listing refuse the board's chip. The
// page must show a refused outcome that names the release step with a plain
// reason, offer no Try again, and write nothing.
async function runIncompatibleRelease() {
  const headline = `(document.getElementById('browser-flash-outcome-headline')||{}).textContent||''`;
  const reason = `(document.getElementById('browser-flash-outcome-reason')||{}).textContent||''`;
  cfg.incompatible = true;
  await plug("A", "unknown");
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-outcome"), 60000, "the refused outcome");
  const h = await cdp.eval(headline);
  const r = await cdp.eval(reason);
  const log = await fullLog();
  const writes = log.filter((e) => e.op === "writeFlash" && e.board === "A").length;
  check("the refused outcome names the release step", /^Refused while downloading the firmware$/.test(h), `headline=${JSON.stringify(h)}`);
  check("the refusal gives the release's plain reason", /complete release matches this board/.test(r), `reason=${JSON.stringify(r)}`);
  check("the refusal reason has no internal text", !/browserflash:|\/flash\/|\?|HTTP/.test(r), `reason=${JSON.stringify(r)}`);
  check("no Try again is shown for a refusal", !(await cdp.eval(visible("browser-flash-outcome-retry"))));
  check("the mode panel stays hidden", !(await cdp.eval(shown("browser-flash-mode-panel"))));
  check("no board write happened", writes === 0, `writeFlash calls=${writes}`);
}

// runSettingsError leaves the Wi-Fi network name empty and presses Flash. The form must
// stay on screen with a refused outcome that names the field and offers no Try again.
// Nothing is written; filling the name and pressing Flash again must write and verify.
async function runSettingsError() {
  const reason = `(document.getElementById('browser-flash-outcome-reason')||{}).textContent||''`;
  const next = `(document.getElementById('browser-flash-outcome-next')||{}).textContent||''`;
  const headline = `(document.getElementById('browser-flash-outcome-headline')||{}).textContent||''`;
  cfg.delayMs = 0;
  await plug("A", "unknown");
  await connectBoard();
  await fill("browser-flash-wifi-password", "harness-pass-123");
  await waitFor(enabled("browser-flash-write"), 10000, "the Flash button to enable");
  await click("browser-flash-write");
  await waitFor(shown("browser-flash-outcome"), 60000, "the settings outcome");
  await sleep(1000);
  const h = await cdp.eval(headline);
  const r = await cdp.eval(reason);
  const n = await cdp.eval(next);
  let log = await fullLog();
  check("the settings outcome is refused while checking the settings", /^Refused while checking the settings/.test(h), `headline=${JSON.stringify(h)}`);
  check("the reason names the Wi-Fi network name (SSID) as the form labels it", r.includes("Wi-Fi network name (SSID)"), `reason=${JSON.stringify(r)}`);
  check("the reason has no internal prefix or NVS key", !/browserflash:|wifi_ssid|wifi_pass/.test(r), `reason=${JSON.stringify(r)}`);
  check("the outcome asks to correct the setting and Flash again", /Flash board again/.test(n) && !/cable|Try again|Retry/i.test(n), `next=${JSON.stringify(n)}`);
  check("the mode panel stays visible", await cdp.eval(shown("browser-flash-mode-panel")));
  check("no Try again is shown", !(await cdp.eval(visible("browser-flash-outcome-retry"))));
  check("the Flash board button is usable", await cdp.eval(enabled("browser-flash-write")));
  check("the password entered stays in the form", (await cdp.eval(`document.getElementById('browser-flash-wifi-password').value`)) === "harness-pass-123");
  const writesBefore = log.filter((e) => CALL_OPS(e) && MUTATING(e));
  check("a settings error writes and erases nothing", writesBefore.length === 0, `erase/write calls=${writesBefore.length}`);

  await fill("browser-flash-wifi-ssid", "HarnessNet");
  await waitFor(enabled("browser-flash-write"), 10000, "the Flash button after correcting the name");
  await click("browser-flash-write");
  await waitFor(`${badge} === 'Written and verified'`, 90000, "the Written and verified badge after the corrected Flash");
  log = await fullLog();
  const writes = log.filter((e) => e.op === "writeFlash" && e.board === "A").length;
  check("the corrected second Flash click writes the board", writes >= 4, `writeFlash calls=${writes}`);
  await verifyReleaseOnA();
}

// runLongWifiPassword fills a 5000-character Wi-Fi password on a new board. The form must
// stay, the password must be named as too long, and no enrolment code or erase or write may run.
async function runLongWifiPassword() {
  const reason = `(document.getElementById('browser-flash-outcome-reason')||{}).textContent||''`;
  const next = `(document.getElementById('browser-flash-outcome-next')||{}).textContent||''`;
  const headline = `(document.getElementById('browser-flash-outcome-headline')||{}).textContent||''`;
  cfg.delayMs = 0;
  await plug("A", "unknown");
  await connectBoard();
  await fill("browser-flash-wifi-ssid", "HarnessNet");
  await fill("browser-flash-wifi-password", "p".repeat(5000));
  await waitFor(enabled("browser-flash-write"), 10000, "the Flash button to enable");
  await click("browser-flash-write");
  await waitFor(shown("browser-flash-outcome"), 60000, "the settings outcome");
  await sleep(1000);
  const h = await cdp.eval(headline);
  const r = await cdp.eval(reason);
  const n = await cdp.eval(next);
  const pageText = await cdp.eval("document.body.innerText");
  const log = await fullLog();
  check("the outcome is refused while checking the settings", /^Refused while checking the settings/.test(h), `headline=${JSON.stringify(h)}`);
  check("the reason names the Wi-Fi password and says it is too long", r.includes("Wi-Fi password") && /too long/.test(r), `reason=${JSON.stringify(r)}`);
  check("the page never says the board may not run", !/may not run/.test(pageText));
  check("the next step asks to shorten the value and Flash again", /Flash board again/.test(n) && !/cable|Try again|Retry/i.test(n), `next=${JSON.stringify(n)}`);
  check("the mode panel stays visible", await cdp.eval(shown("browser-flash-mode-panel")));
  check("no Try again is shown", !(await cdp.eval(visible("browser-flash-outcome-retry"))));
  check("the password stays in the form", (await cdp.eval(`document.getElementById('browser-flash-wifi-password').value.length`)) === 5000);
  check("no enrolment code is requested before the settings are checked", cfg.enrolRequests === 0, `enrolment requests=${cfg.enrolRequests}`);
  const mutating = log.filter((e) => CALL_OPS(e) && MUTATING(e));
  check("an over-long value erases and writes nothing", mutating.length === 0, `erase/write calls=${mutating.length}`);
}

// runReenrolTwice enrols board A, re-enrols it without reloading the page, and checks
// that each enrolment gets its own password. Reconnect and a routine re-flash must leave
// the board's identity unchanged. A failed new-board write on board B must retry with the
// same identity image.
async function runReenrolTwice() {
  cfg.delayMs = 0;
  await plug("A", "unknown");
  await connectBoard();
  await enterFormAndWrite("new-board");
  await waitFor(`${badge} === 'Written and verified'`, 90000, "the first Written and verified badge");
  const pw1 = await recordSticker();
  check("the first enrolment shows a 10-character sticker password", pw1.length === 10, `length=${pw1.length}`);
  check("the board holds the first password", await identityHolds("A", pw1));

  cfg.boardCheck = BOARD_CHECKS.caller;
  await waitFor(enabled("browser-flash-connect"), 10000, "the Connect button");
  await click("browser-flash-connect");
  const stored1 = await waitStickerShown("the stored password after reconnect");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after reconnect");
  check("reconnect shows the stored first password unchanged", stored1 === pw1, `stored=${stored1.length}`);
  await recordSticker();

  await enterFormAndWrite("reenrol");
  await waitFor(`(()=>{const t=${PANEL_PASSWORD}; return t.length===10 && t!==${id(pw1)};})()`, 90000, "the re-enrolled password");
  await sleep(1000);
  const pw2 = await recordSticker();
  check("a re-enrol without reload gets a different password", pw2.length === 10 && pw2 !== pw1, `pw1=${pw1} pw2=${pw2}`);
  check("the board holds the second password", await identityHolds("A", pw2));
  check("the board no longer holds the first password", !(await identityHolds("A", pw1)));
  const identAfterReenrol = await identityHash("A");

  await waitFor(enabled("browser-flash-connect"), 10000, "the Connect button after re-enrol");
  await click("browser-flash-connect");
  const stored2 = await waitStickerShown("the stored password after the second reconnect");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel after the second reconnect");
  check("reconnect after re-enrol shows the second password", stored2 === pw2);
  await recordSticker();

  await cdp.eval("window.__fake.log.push({op:'HARNESS routine-write'})");
  await enterFormAndWrite("routine");
  await waitFor(`window.__fake.log.slice(window.__fake.log.findIndex(e=>e.op==='HARNESS routine-write')).some(e=>e.op==='transport.setRTS')`, 90000, "the routine re-flash restart");
  await sleep(2000);
  const log = await fullLog();
  const mark = log.findIndex((e) => e.op === "HARNESS routine-write");
  const routineIdentityWrites = log.slice(mark).filter((e) => e.op === "writeFlash" && e.board === "A" && e.address === IDENTITY_OFFSET);
  check("a routine re-flash writes no identity partition", routineIdentityWrites.length === 0, `identity writes=${routineIdentityWrites.length}`);
  check("a routine re-flash leaves the identity partition unchanged", (await identityHash("A")) === identAfterReenrol);
  check("the board still holds the second password after a routine re-flash", await identityHolds("A", pw2));

  // Failed write then retry on board B, which has never been enrolled.
  await cdp.eval("window.__fake.failAt = 0x3d0000");
  await plug("B", "unknown");
  await waitFor(enabled("browser-flash-connect"), 10000, "the Connect button for board B");
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel for board B");
  await enterFormAndWrite("new-board");
  await waitFor(`${shown("browser-flash-outcome")} || ${shown("browser-flash-write-failure")}`, 90000, "the failed outcome for board B");
  await cdp.eval("window.__fake.failAt = null");
  await waitFor(enabled("browser-flash-connect"), 10000, "the Connect button after the failed write");
  await click("browser-flash-connect");
  await waitFor(shown("browser-flash-mode-panel"), 60000, "the mode panel for the retry");
  await enterFormAndWrite(null);
  await waitFor(`${badge} === 'Written and verified'`, 90000, "the Written and verified badge after the retry");
  await sleep(1000);
  const pwRetry = await recordSticker();
  const idWrites = await identityWritesOn("B");
  const failed = idWrites.filter((e) => e.op === "writeFlash.failed");
  const okWrites = idWrites.filter((e) => e.op === "writeFlash");
  check("the failed write attempted the identity partition", failed.length >= 1, `failed=${failed.length}`);
  check("the retry wrote the identity partition", okWrites.length >= 1, `ok=${okWrites.length}`);
  const hashes = new Set(idWrites.map((e) => e.hash));
  check("the retry writes the same identity image as the failed write", hashes.size === 1, `distinct hashes=${hashes.size}`);
  check("the board holds the password shown after the retry", await identityHolds("B", pwRetry));
}

// ---- main --------------------------------------------------------------------------
async function main() {
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  const port = server.address().port;
  const devtoolsPort = 9300 + Math.floor(Math.random() * 400);
  const userDir = mkdtempSync(join(tmpdir(), "bf-repro-"));
  let session = null;
  let exitCode = 1;
  try {
    session = await connectChrome(devtoolsPort, userDir);
    cdp = session;
    await cdp.send("Page.enable");
    await cdp.send("Runtime.enable");
    await cdp.send("Page.addScriptToEvaluateOnNewDocument", { source: PAGE_INIT });
    await cdp.send("Page.navigate", { url: `http://127.0.0.1:${port}/flash` });
    await waitFor("!!window.leafLabBrowserFlash && typeof window.leafLabBrowserFlash.abandon === 'function'", 60000, "the flash tool to boot");
    // Record every abandon so the harness can split calls before and after it.
    await cdp.eval(`(()=>{const api=window.leafLabBrowserFlash; const orig=api.abandon; api.abandon=function(...a){ window.__fake.log.push({op:'ABANDON', t: performance.now()}); return orig.apply(this, a); }; return true;})()`);
    await waitFor(shown("browser-flash-connect-panel"), 30000, "the connect panel");
    console.log(`scenario ${scenario} on port ${port}, Chrome ${devtoolsPort}`);
    const runners = {
      "stall-retry": runStallRetry,
      "reenrol-swap": runReenrolSwap,
      normal: runNormal,
      "stall-then-flash": runStallThenFlash,
      "release-502": () => run502("release"),
      "part-502": () => run502("part"),
      "enrol-502": () => run502("enrol"),
      "connect-network": () => runConnectError("NetworkError", "Failed to open serial port."),
      "connect-not-found": () => runConnectError("NotFoundError", "No port was selected."),
      "reenrol-erase-fail": runReenrolEraseFail,
      "settings-error": runSettingsError,
      "long-wifi-password": runLongWifiPassword,
      "incompatible-release": runIncompatibleRelease,
      "reenrol-twice": runReenrolTwice,
      "verify-readback": runVerifyReadback,
      "reenrol-erase-throw": runReenrolEraseThrow,
    };
    await runners[scenario]();
    const failed = results.filter((r) => !r.ok);
    console.log(`\n${scenario}: ${results.length - failed.length}/${results.length} checks passed`);
    exitCode = failed.length === 0 ? 0 : 1;
  } catch (err) {
    console.error(`FAIL  harness error: ${err.message}`);
    exitCode = 1;
  } finally {
    try {
      session?.ws.close();
    } catch (_) {}
    session?.chrome?.kill();
    server.close();
    await sleep(500);
    try {
      rmSync(userDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    } catch (_) {
      console.error(`note: could not remove ${userDir}`);
    }
  }
  process.exit(exitCode);
}

main();
