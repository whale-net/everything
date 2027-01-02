// Headless-Chrome repro for the interactive 3D viewer. Serves page.html, the
// viewer module, the vendored three.js modules and daisyUI CSS, swaps in fake
// STL responses per scenario, and drives the page over the DevTools protocol.
// Run through run_repro.sh.
//
// Usage: node harness.mjs <scenario>
//   normal               default model loads, shows its size in mm, and
//                        orbit/zoom/pan/reset work in light and dark themes.
//   no-webgl             WebGL unavailable: plain language inline error,
//                        download link still works.
//   module-load-fail     model_viewer.js or a three.js module fails to load:
//                        the fallback message shows and download still works.
//   stale-version        an outdated asset version 404s: "LeafLab was updated"
//                        with a Reload button.
//   switch-while-loading selecting another model while loading drops the
//                        earlier result from both preview and download.
//   phone-width          layout at phone width, canvas resizes and leaves room
//                        to scroll the page.
//   edit-render-download editing a size renders and updates preview/download.
//   rapid-edits          several edits while rendering settle on the last value.
//   invalid-value        invalid input shows inline errors and starts no render.
//   cancel               cancelling a render keeps values and offers Render.
//   engine-download-fail engine download failure says so, Retry succeeds.
//   out-of-memory        memory failure has its own message and Reset.
//   script-error         script failure has its own message.
//   switch-model-while-rendering  leaving the page drops the running render.
//   light-theme, night-theme      customizer is usable in both themes.

import http from "node:http";
import { spawn } from "node:child_process";
import {
	mkdirSync,
	mkdtempSync,
	readFileSync,
	rmSync,
	writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { createHash } from "node:crypto";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const SCENARIOS = [
	"normal",
	"no-webgl",
	"module-load-fail",
	"stale-version",
	"switch-while-loading",
	"phone-width",
	"edit-render-download",
	"rapid-edits",
	"invalid-value",
	"cancel",
	"engine-download-fail",
	"out-of-memory",
	"script-error",
	"switch-model-while-rendering",
	"light-theme",
	"night-theme",
];

const scenario = process.argv[2];
if (!SCENARIOS.includes(scenario)) {
	console.error(`scenario must be one of ${SCENARIOS.join(", ")}`);
	process.exit(2);
}

const ENV_PATHS = {
	MODEL_VIEWER_REPRO_HARNESS: process.env.MODEL_VIEWER_REPRO_HARNESS,
	MODEL_VIEWER_JS: process.env.MODEL_VIEWER_JS,
	MODEL_SCENE_JS: process.env.MODEL_SCENE_JS,
	MODEL_CUSTOMIZE_JS: process.env.MODEL_CUSTOMIZE_JS,
	MODEL_RENDERER_JS: process.env.MODEL_RENDERER_JS,
	THREE_MODULE_JS: process.env.THREE_MODULE_JS,
	THREE_CORE_JS: process.env.THREE_CORE_JS,
	STL_LOADER_JS: process.env.STL_LOADER_JS,
	ORBIT_CONTROLS_JS: process.env.ORBIT_CONTROLS_JS,
	DAISYUI_CSS: process.env.DAISYUI_CSS,
};
for (const [name, value] of Object.entries(ENV_PATHS)) {
	if (!value) {
		console.error(`environment variable ${name} must be set`);
		process.exit(2);
	}
}
const CHROME = process.env.CHROME_BIN || "/usr/bin/google-chrome";
const SHOT_DIR =
	process.env.REPRO_SCREENSHOT_DIR || join(tmpdir(), "model_viewer_repro");
mkdirSync(SHOT_DIR, { recursive: true });

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const FALLBACK_MESSAGE =
	"The interactive 3D preview could not load. The STL download above still works.";
const PAGE_HTML = readFileSync(join(HERE, "page.html"), "utf8");
const MODELS_CSP =
	"default-src 'self'; script-src 'self'; connect-src 'self' blob:; style-src 'self'; img-src 'self' data: blob:";
const FILLER = "<p>Filler content below the preview.</p>".repeat(40);

// ---- fake STL models ---------------------------------------------------------
const MODELS = {
	smart_pot: { name: "Smart pot", dims: [42, 30, 12] },
	mux_box: { name: "Mux box body", dims: [36, 26, 16] },
	alpha: { name: "Alpha model", dims: [42, 30, 12] },
	beta: { name: "Beta model", dims: [64, 18, 9] },
};
function modelForId(id) {
	return MODELS[id] || { name: `Model ${id}`, dims: [20, 20, 5] };
}
function expectedSize(id) {
	const [x, y, z] = modelForId(id).dims;
	return `Size: ${x.toFixed(1)} × ${y.toFixed(1)} × ${z.toFixed(1)} mm`;
}
const MODEL_PARAMETERS = {
	smart_pot: [
		{ Name: "liner_base_d", Label: "Liner diameter at the outside base", Measure: "Put calipers across the outside bottom of the nursery pot liner.", Unit: "mm", Default: 90, Min: 75, Max: 95, Step: 5, Mates: ["sensor_clip"] },
		{ Name: "liner_top_d", Label: "Liner diameter at the outside rim", Measure: "Put calipers across the outside rim of the nursery pot liner.", Unit: "mm", Default: 120, Min: 105, Max: 145, Step: 5, Mates: ["sensor_clip"] },
		{ Name: "liner_h", Label: "Liner height from outside bottom to rim", Measure: "Put calipers from the outside bottom to the top rim of the nursery pot liner.", Unit: "mm", Default: 100, Min: 80, Max: 130, Step: 5, Mates: ["sensor_clip"] },
	],
	mux_box: [
		{ Name: "mux_board_l", Label: "Mux board length along its long edge", Measure: "Put calipers along the long edge of the TCA9548A board.", Unit: "mm", Default: 31.5, Min: 24, Max: 40, Step: 0.1, Mates: ["mux_lid"] },
		{ Name: "mux_board_w", Label: "Mux board width across its short edge", Measure: "Put calipers across the short edge of the TCA9548A board.", Unit: "mm", Default: 21.4, Min: 20.5, Max: 30, Step: 0.1, Mates: ["mux_lid"] },
		{ Name: "mux_hole_inset", Label: "Mux board hole inset from a corner", Measure: "Put calipers from a corner of the TCA9548A board to the centre of its mounting hole.", Unit: "mm", Default: 4.5, Min: 3, Max: 6, Step: 0.5, Mates: [] },
	],
};
const FIXED_NOTES = {
	smart_pot: "The side mux bay is fixed at 34 × 38 × 20 mm inside for the TCA9548A (HW-617), so it does not change with the liner size.",
};
function parametersFor(id) {
	return MODEL_PARAMETERS[id] || [];
}
function escapeHTML(value) {
	return String(value)
		.replaceAll("&", "&amp;")
		.replaceAll("<", "&lt;")
		.replaceAll(">", "&gt;")
		.replaceAll('"', "&quot;");
}
function parameterBlocks(id) {
	const parameters = parametersFor(id);
	if (parameters.length === 0) {
		return "";
	}
	return `<div class="grid gap-4">${parameters
		.map((p) => {
			const mates = p.Mates.join(", ");
			return `<div class="space-y-1" data-parameter="${escapeHTML(p.Name)}" data-mates="${escapeHTML(mates)}">
				<label class="font-medium" for="param-${escapeHTML(p.Name)}">${escapeHTML(p.Label)}</label>
				<div class="flex flex-wrap items-center gap-2">
					<input id="param-${escapeHTML(p.Name)}" name="${escapeHTML(p.Name)}" type="number" class="input input-bordered w-32" value="${p.Default}" data-default="${p.Default}" min="${p.Min}" max="${p.Max}" step="${p.Step}" autocomplete="off" disabled/>
					<span class="text-sm text-base-content/70">${escapeHTML(p.Unit)}</span>
					<button type="button" class="btn btn-ghost btn-sm" data-param-reset="${escapeHTML(p.Name)}" disabled>Reset</button>
				</div>
				<p class="text-sm text-base-content/70">${escapeHTML(p.Measure)}</p>
				${mates ? `<p class="text-sm text-base-content/70">Use the same value on: ${escapeHTML(mates)}</p>` : ""}
				<p id="param-${escapeHTML(p.Name)}-error" class="text-sm text-error" data-param-error hidden></p>
			</div>`;
		})
		.join("")}</div>`;
}
function boxSTL(dims) {
	const [sx, sy, sz] = dims;
	const hx = sx / 2;
	const hy = sy / 2;
	const hz = sz / 2;
	const v = [
		[-hx, -hy, -hz],
		[hx, -hy, -hz],
		[hx, hy, -hz],
		[-hx, hy, -hz],
		[-hx, -hy, hz],
		[hx, -hy, hz],
		[hx, hy, hz],
		[-hx, hy, hz],
	];
	const faces = [
		[0, 3, 2],
		[0, 2, 1],
		[4, 5, 6],
		[4, 6, 7],
		[0, 1, 5],
		[0, 5, 4],
		[3, 7, 6],
		[3, 6, 2],
		[0, 4, 7],
		[0, 7, 3],
		[1, 2, 6],
		[1, 6, 5],
	];
	const buf = Buffer.alloc(84 + faces.length * 50);
	buf.write("LeafLab model viewer repro box", 0, "ascii");
	buf.writeUInt32LE(faces.length, 80);
	let off = 84;
	for (const [a, b, c] of faces) {
		const p0 = v[a];
		const p1 = v[b];
		const p2 = v[c];
		const ux = p1[0] - p0[0];
		const uy = p1[1] - p0[1];
		const uz = p1[2] - p0[2];
		const wx = p2[0] - p0[0];
		const wy = p2[1] - p0[1];
		const wz = p2[2] - p0[2];
		let nx = uy * wz - uz * wy;
		let ny = uz * wx - ux * wz;
		let nz = ux * wy - uy * wx;
		const len = Math.hypot(nx, ny, nz) || 1;
		nx /= len;
		ny /= len;
		nz /= len;
		for (const val of [
			nx, ny, nz,
			p0[0], p0[1], p0[2],
			p1[0], p1[1], p1[2],
			p2[0], p2[1], p2[2],
		]) {
			buf.writeFloatLE(val, off);
			off += 4;
		}
		buf.writeUInt16LE(0, off);
		off += 2;
	}
	return buf;
}
const stlBuffers = new Map();
for (const id of Object.keys(MODELS)) {
	stlBuffers.set(id, boxSTL(MODELS[id].dims));
}

// ---- server state ------------------------------------------------------------
const cfg = {
	failViewer: false,
	failThree: false,
	staleStl: false,
	requests: [],
	pageLoads: {},
	workerPlans: [],
	workerCalls: [],
	defaultWorkerPlan: { action: "render", delayMs: 40 },
};
let held = null;
function holdStlFor(id) {
	let resolveArrived;
	const arrived = new Promise((resolve) => {
		resolveArrived = resolve;
	});
	held = { id, arrived, resolveArrived, responses: [], released: false };
	return held;
}
function releaseHeld() {
	if (!held) {
		return;
	}
	held.released = true;
	for (const res of held.responses) {
		sendStl(res, held.id);
	}
	held.responses = [];
}

const FAKE_WORKER_SOURCE = `
function makeSTL(marker) {
	const bytes = new Uint8Array(134);
	const header = ("LeafLab custom repro " + marker).slice(0, 79);
	for (let i = 0; i < header.length; i++) bytes[i] = header.charCodeAt(i);
	const view = new DataView(bytes.buffer);
	view.setUint32(80, 1, true);
	view.setFloat32(84, 0, true);
	view.setFloat32(88, 0, true);
	view.setFloat32(92, 1, true);
	view.setFloat32(96, 0, true);
	view.setFloat32(100, 0, true);
	view.setFloat32(104, 0, true);
	view.setFloat32(108, 10, true);
	view.setFloat32(112, 0, true);
	view.setFloat32(116, 0, true);
	view.setFloat32(120, 0, true);
	view.setFloat32(124, 10, true);
	view.setFloat32(128, 0, true);
	return bytes;
}
self.onmessage = async (event) => {
	const m = event.data || {};
	try {
		const resp = await fetch("/__repro/worker_plan?generation=" + encodeURIComponent(m.generation));
		const plan = await resp.json();
		if (plan.delayMs) await new Promise((resolve) => setTimeout(resolve, plan.delayMs));
		if (plan.hold) return;
		if (plan.action === "fail") {
			self.postMessage({ type: "result", generation: m.generation, ok: false, error: plan.error });
			return;
		}
		const values = m.values || {};
		const marker = Object.keys(values).sort().map((k) => k + "=" + values[k]).join(",");
		const bytes = makeSTL(marker);
		self.postMessage({ type: "result", generation: m.generation, ok: true, stl: bytes.buffer }, [bytes.buffer]);
	} catch (error) {
		self.postMessage({ type: "result", generation: m.generation, ok: false, error: { kind: "script", message: String(error) } });
	}
};
`;

const staticAssets = {
	"/models/assets/v1/model_viewer.js": [
		readFileSync(ENV_PATHS.MODEL_VIEWER_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/model_customize.js": [
		readFileSync(ENV_PATHS.MODEL_CUSTOMIZE_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/model_renderer.js": [
		readFileSync(ENV_PATHS.MODEL_RENDERER_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/openscad_worker.js": [
		Buffer.from(FAKE_WORKER_SOURCE, "utf8"),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/model_scene.js": [
		readFileSync(ENV_PATHS.MODEL_SCENE_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/three.module.min.js": [
		readFileSync(ENV_PATHS.THREE_MODULE_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/three.core.min.js": [
		readFileSync(ENV_PATHS.THREE_CORE_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/STLLoader.js": [
		readFileSync(ENV_PATHS.STL_LOADER_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/OrbitControls.js": [
		readFileSync(ENV_PATHS.ORBIT_CONTROLS_JS),
		"text/javascript; charset=utf-8",
	],
	"/models/assets/v1/daisyui.css": [
		readFileSync(ENV_PATHS.DAISYUI_CSS),
		"text/css; charset=utf-8",
	],
};

function modelPageHTML(id) {
	const model = modelForId(id);
	const stlURL = `/models/assets/v1/${id}.stl`;
	const parameters = parametersFor(id);
	const fixedNote = FIXED_NOTES[id] || "";
	return PAGE_HTML
		.replaceAll("__DOWNLOAD_HREF__", stlURL)
		.replaceAll("__DOWNLOAD_NAME__", `leaflab-${id}.stl`)
		.replaceAll("__STL_URL__", stlURL)
		.replaceAll("__MODEL_NAME__", model.name)
		.replaceAll("__MODEL_ID__", id)
		.replaceAll("__FILLER__", FILLER)
		.replaceAll("__VIEWER_URL__", "/models/assets/v1/model_viewer.js")
		.replaceAll(
			"__RESET_ALL_BUTTON__",
			parameters.length > 0
				? '<button id="model-parameters-reset-all" type="button" class="btn btn-ghost btn-sm" disabled>Reset all</button>'
				: "",
		)
		.replaceAll(
			"__NO_PARAMS_NOTE__",
			parameters.length > 0
				? ""
				: '<p id="model-parameters-note" class="text-sm text-base-content/70">Has no adjustable sizes.</p>',
		)
		.replaceAll(
			"__FIXED_NOTE__",
			fixedNote
				? `<p id="model-parameters-fixed" class="text-sm text-base-content/70">${escapeHTML(fixedNote)}</p>`
				: "",
		)
		.replaceAll("__CUSTOMIZER_PARAMS__", parameterBlocks(id));
}

function sendStl(res, id) {
	const body = stlBuffers.get(id) || boxSTL(modelForId(id).dims);
	if (res.writableEnded || res.destroyed) {
		return;
	}
	try {
		res.writeHead(200, {
			"Content-Type": "model/stl",
			"Content-Length": body.length,
			"Content-Disposition": `attachment; filename="leaflab-${id}.stl"`,
		});
		res.end(body);
	} catch (_) {
		// Client navigated away while the response was held.
	}
}

const server = http.createServer((req, res) => {
	const url = new URL(req.url, "http://127.0.0.1");
	const pathname = url.pathname;
	cfg.requests.push(pathname);

	if (req.method === "GET" && pathname === "/__repro/worker_plan") {
		const plan =
			cfg.workerPlans.length > 0
				? cfg.workerPlans.shift()
				: cfg.defaultWorkerPlan;
		cfg.workerCalls.push({
			generation: url.searchParams.get("generation"),
			plan,
			at: Date.now(),
		});
		res.writeHead(200, {
			"Content-Type": "application/json; charset=utf-8",
			"Cache-Control": "no-store",
		});
		res.end(JSON.stringify(plan));
		return;
	}
	if (req.method === "GET" && pathname === "/favicon.ico") {
		res.writeHead(204);
		res.end();
		return;
	}
	const pageMatch = pathname.match(/^\/models\/([A-Za-z0-9_]+)$/);
	if (req.method === "GET" && pageMatch) {
		cfg.pageLoads[pathname] = (cfg.pageLoads[pathname] || 0) + 1;
		const body = modelPageHTML(pageMatch[1]);
		res.writeHead(200, {
			"Content-Type": "text/html; charset=utf-8",
			"Cache-Control": "no-store",
			"Content-Security-Policy": MODELS_CSP,
		});
		res.end(body);
		return;
	}
	if (req.method === "GET" && pathname.startsWith("/models/assets/v1/")) {
		const name = pathname.slice("/models/assets/v1/".length);
		const csp = { "Content-Security-Policy": MODELS_CSP };
		if (name === "model_viewer.js" && cfg.failViewer) {
			res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8", ...csp });
			res.end("not found");
			return;
		}
		if (name === "three.module.min.js" && cfg.failThree) {
			res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8", ...csp });
			res.end("not found");
			return;
		}
		if (staticAssets[pathname]) {
			const [body, type] = staticAssets[pathname];
			res.writeHead(200, { "Content-Type": type, ...csp });
			res.end(body);
			return;
		}
		if (name.endsWith(".stl")) {
			const id = name.slice(0, -4);
			if (cfg.staleStl) {
				res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8", ...csp });
				res.end("LeafLab was updated, reload the page.");
				return;
			}
			if (held && held.id === id && !held.released) {
				held.responses.push(res);
				held.resolveArrived(id);
				return;
			}
			sendStl(res, id);
			return;
		}
	}
	res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8" });
	res.end("not found");
});

// ---- Chrome and DevTools protocol ----------------------------------------------
let cdp = null;
let serverPort = 0;
let pageErrors = [];

async function connectChrome(port, userDir) {
	const chrome = spawn(
		CHROME,
		[
			"--headless=new",
			"--no-sandbox",
			"--no-first-run",
			"--disable-extensions",
			"--disable-dev-shm-usage",
			"--enable-unsafe-swiftshader",
			"--ignore-gpu-blocklist",
			`--remote-debugging-port=${port}`,
			`--user-data-dir=${userDir}`,
			"about:blank",
		],
		{ stdio: "ignore" },
	);
	let target = null;
	for (let i = 0; i < 100 && !target; i++) {
		await sleep(200);
		try {
			const resp = await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, {
				method: "PUT",
			});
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
			if (m.error) {
				reject(new Error(JSON.stringify(m.error)));
			} else {
				resolve(m.result);
			}
		} else if (m.method === "Runtime.exceptionThrown") {
			pageErrors.push(
				m.params?.exceptionDetails?.exception?.description ||
					m.params?.exceptionDetails?.text ||
					"page exception",
			);
		}
	};
	const send = (method, params = {}) =>
		new Promise((resolve, reject) => {
			const id = ++nextID;
			pending.set(id, { resolve, reject });
			ws.send(JSON.stringify({ id, method, params }));
		});
	const eval_ = async (expression) => {
		const r = await send("Runtime.evaluate", {
			expression,
			awaitPromise: true,
			returnByValue: true,
		});
		if (r.exceptionDetails) {
			throw new Error(
				`page eval failed: ${
					r.exceptionDetails.exception?.description ||
					r.exceptionDetails.text
				}`,
			);
		}
		return r.result.value;
	};
	return { chrome, ws, send, eval: eval_ };
}

// ---- page helpers ------------------------------------------------------------
const results = [];
function check(label, ok, detail) {
	results.push({ label, ok, detail });
	console.log(`${ok ? "PASS" : "FAIL"}  ${label}${detail ? `  (${detail})` : ""}`);
}

async function safeEval(expression) {
	try {
		return await cdp.eval(expression);
	} catch (_) {
		return undefined;
	}
}

async function waitFor(expr, timeoutMs, label) {
	const end = Date.now() + timeoutMs;
	while (Date.now() < end) {
		if (await safeEval(`!!(${expr})`)) {
			return;
		}
		await sleep(150);
	}
	throw new Error(`timed out after ${timeoutMs}ms waiting for ${label}`);
}

async function waitForServer(predicate, timeoutMs, label) {
	const end = Date.now() + timeoutMs;
	while (Date.now() < end) {
		if (predicate()) {
			return;
		}
		await sleep(100);
	}
	throw new Error(`timed out after ${timeoutMs}ms waiting for ${label}`);
}

async function navigateTo(path) {
	await cdp.send("Page.navigate", {
		url: `http://127.0.0.1:${serverPort}${path}`,
	});
	await waitFor(
		`location.pathname === ${JSON.stringify(path)} && document.readyState === "complete"`,
		15000,
		`page ${path}`,
	);
}

async function waitReady(id, timeoutMs = 30000) {
	const want = expectedSize(id);
	await waitFor(
		`(()=>{const e=document.getElementById("model-viewer-size"); return !!e && !e.hidden && e.textContent === ${JSON.stringify(want)};})()`,
		timeoutMs,
		`model ${id} to render (${want})`,
	);
}

async function waitErrorText(timeoutMs = 30000) {
	await waitFor(
		`(()=>{const w=document.getElementById("model-viewer-error-wrap"); const e=document.getElementById("model-viewer-error"); return !!w && !w.hidden && !!e && !e.hidden && e.textContent.trim().length > 0;})()`,
		timeoutMs,
		"viewer inline error",
	);
	return cdp.eval(`document.getElementById("model-viewer-error").textContent`);
}

async function canvasRect() {
	return cdp.eval(`(()=>{
		window.scrollTo(0, 0);
		const host = document.getElementById("model-viewer-canvas");
		const canvas = host.querySelector("canvas");
		const r = (canvas || host).getBoundingClientRect();
		const hr = host.getBoundingClientRect();
		return {x: r.x, y: r.y, width: r.width, height: r.height, hostWidth: hr.width, hostHeight: hr.height};
	})()`);
}

async function screenshot(rect, filename) {
	const r = await cdp.send("Page.captureScreenshot", {
		format: "png",
		clip: {
			x: Math.round(rect.x),
			y: Math.round(rect.y),
			width: Math.max(1, Math.round(rect.width)),
			height: Math.max(1, Math.round(rect.height)),
			scale: 1,
		},
	});
	const buf = Buffer.from(r.data, "base64");
	const hash = createHash("sha256").update(buf).digest("hex");
	let saved = "";
	if (filename) {
		saved = join(SHOT_DIR, filename);
		writeFileSync(saved, buf);
	}
	return { hash, saved };
}

async function screenshotHash(rect) {
	return (await screenshot(rect)).hash;
}

async function mouseDrag(rect, { button = "left", buttons = 1, dx = 0, dy = 0 }) {
	const x = rect.x + rect.width / 2;
	const y = rect.y + rect.height / 2;
	await cdp.send("Input.dispatchMouseEvent", {
		type: "mouseMoved",
		x,
		y,
		button: "none",
		buttons: 0,
	});
	await cdp.send("Input.dispatchMouseEvent", {
		type: "mousePressed",
		x,
		y,
		button,
		buttons,
		clickCount: 1,
	});
	for (let i = 1; i <= 8; i++) {
		await cdp.send("Input.dispatchMouseEvent", {
			type: "mouseMoved",
			x: x + (dx * i) / 8,
			y: y + (dy * i) / 8,
			button,
			buttons,
		});
		await sleep(20);
	}
	await cdp.send("Input.dispatchMouseEvent", {
		type: "mouseReleased",
		x: x + dx,
		y: y + dy,
		button,
		buttons: 0,
		clickCount: 1,
	});
}

async function mouseWheel(rect, deltaY) {
	const x = rect.x + rect.width / 2;
	const y = rect.y + rect.height / 2;
	await cdp.send("Input.dispatchMouseEvent", {
		type: "mouseWheel",
		x,
		y,
		deltaX: 0,
		deltaY,
		button: "none",
		buttons: 0,
	});
}

async function downloadState() {
	return cdp.eval(`(async()=>{
		const a = document.getElementById("model-download");
		if (!a) return {missing: true};
		const cs = getComputedStyle(a);
		const r = a.getBoundingClientRect();
		let fetchInfo = {ok: false, type: "", len: 0};
		try {
			const resp = await fetch(a.getAttribute("href"));
			fetchInfo.ok = resp.ok;
			fetchInfo.type = resp.headers.get("content-type") || "";
			fetchInfo.len = (await resp.arrayBuffer()).byteLength;
		} catch (e) {
			fetchInfo.error = String(e);
		}
		return {
			href: a.getAttribute("href"),
			download: a.getAttribute("download"),
			hidden: a.hidden,
			ariaDisabled: a.getAttribute("aria-disabled"),
			display: cs.display,
			visibility: cs.visibility,
			pointerEvents: cs.pointerEvents,
			width: r.width,
			height: r.height,
			fetchInfo,
		};
	})()`);
}

async function checkDownload(id, label, { expectFetch = true } = {}) {
	const expectedHref = `/models/assets/v1/${id}.stl`;
	const info = await downloadState();
	const visible =
		!!info &&
		!info.missing &&
		!info.hidden &&
		info.display !== "none" &&
		info.visibility !== "hidden" &&
		info.width > 0 &&
		info.height > 0 &&
		info.ariaDisabled !== "true";
	check(
		`${label}: download link is untouched, visible and enabled`,
		visible && info.href === expectedHref,
		JSON.stringify(info),
	);
	if (expectFetch) {
		const wantLen = stlBuffers.get(id)?.length || boxSTL(modelForId(id).dims).length;
		check(
			`${label}: download still serves the STL bytes`,
			info.fetchInfo?.ok === true &&
				/stl/i.test(info.fetchInfo?.type || "") &&
				info.fetchInfo?.len === wantLen,
			JSON.stringify(info.fetchInfo),
		);
	}
	return info;
}

async function setParam(name, value) {
	return cdp.eval(`(() => {
		const el = document.getElementById(${JSON.stringify(`param-${name}`)});
		if (!el) return false;
		const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set;
		setter.call(el, ${JSON.stringify(String(value))});
		el.dispatchEvent(new Event("input", { bubbles: true }));
		return true;
	})()`);
}

async function customizeStatusText() {
	return cdp.eval(
		`(() => { const el = document.getElementById("model-customize-status"); return el ? el.textContent.trim() : ""; })()`,
	);
}

async function waitCustomizeStatus(pattern, timeoutMs = 15000, label = "customize status") {
	await waitFor(
		`(() => { const el = document.getElementById("model-customize-status"); return !!el && ${pattern}.test(el.textContent); })()`,
		timeoutMs,
		label,
	);
}

async function clickCustomizeButton(label) {
	return cdp.eval(`(() => {
		const root = document.getElementById("model-customize-status");
		if (!root) return false;
		const b = [...root.querySelectorAll("button")].find((x) => x.textContent.trim() === ${JSON.stringify(label)});
		if (!b) return false;
		b.click();
		return true;
	})()`);
}

async function customizeDownloadState() {
	return cdp.eval(`(async () => {
		const a = document.getElementById("model-download");
		if (!a) return { missing: true };
		const reason = document.getElementById("model-download-reason");
		const mates = document.getElementById("model-download-mates");
		const href = a.getAttribute("href");
		let head = "";
		let len = 0;
		let ok = false;
		if (href) {
			try {
				const resp = await fetch(href);
				ok = resp.ok;
				const buf = await resp.arrayBuffer();
				len = buf.byteLength;
				const bytes = new Uint8Array(buf);
				head = new TextDecoder().decode(bytes.subarray(0, 84)).replace(/\\u0000/g, "").trim();
			} catch (error) {
				head = "fetch-error:" + String(error);
			}
		}
		return {
			href,
			download: a.getAttribute("download"),
			ariaDisabled: a.getAttribute("aria-disabled"),
			reason: reason ? reason.textContent.trim() : "",
			reasonHidden: reason ? reason.hidden : true,
			mates: mates ? mates.textContent.trim() : "",
			matesHidden: mates ? mates.hidden : true,
			len,
			head,
			ok,
		};
	})()`);
}

async function runEditRenderDownload() {
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	let state = await customizeDownloadState();
	check(
		"packaged STL is linked on open",
		state.href === "/models/assets/v1/smart_pot.stl" &&
			state.download === "leaflab-smart_pot.stl",
		JSON.stringify({ href: state.href, download: state.download }),
	);
	check(
		"engine and renderer are not requested before an edit",
		cfg.workerCalls.length === 0 &&
			!cfg.requests.some((r) => /openscad_worker|model_renderer/.test(r)),
		cfg.requests.filter((r) => /openscad_worker|model_renderer/.test(r)).join(", "),
	);
	check(
		"controls become enabled with default values",
		await cdp.eval(
			`(() => { const i = document.getElementById("param-liner_base_d"); return !!i && !i.disabled && i.value === "90"; })()`,
		),
	);

	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/Ready/", 15000, "customize ready status");
	state = await customizeDownloadState();
	check(
		"custom download filename names the changed parameter",
		state.download === "leaflab-smart_pot_liner_base_d-95.stl",
		state.download,
	);
	check(
		"custom download is a blob with full-detail STL bytes",
		/^blob:/.test(state.href || "") &&
			state.ok &&
			state.len >= 134 &&
			state.head.includes("liner_base_d=95"),
		JSON.stringify({ href: state.href, len: state.len, head: state.head }),
	);
	check(
		"mating part reminder is shown beside the download",
		!state.matesHidden && state.mates.includes("sensor_clip"),
		state.mates,
	);
	check(
		"preview updated and is no longer marked busy",
		await cdp.eval(`(() => {
			const v = document.getElementById("model-viewer");
			const size = document.getElementById("model-viewer-size");
			const err = document.getElementById("model-viewer-error-wrap");
			return !v.hasAttribute("aria-busy") && !size.hidden && size.textContent.length > 0 && err.hidden === true;
		})()`),
	);

	await cdp.eval(`document.getElementById("model-parameters-reset-all").click()`);
	await sleep(200);
	state = await customizeDownloadState();
	check(
		"Reset all restores the packaged default download",
		state.href === "/models/assets/v1/smart_pot.stl" &&
			state.download === "leaflab-smart_pot.stl",
		JSON.stringify({ href: state.href, download: state.download }),
	);
	check(
		"no request leaves LeafLab",
		cfg.requests.every(
			(r) =>
				r === "/favicon.ico" || r.startsWith("/models/") || r.startsWith("/__repro/"),
		),
		cfg.requests.filter(
			(r) =>
				r !== "/favicon.ico" && !r.startsWith("/models/") && !r.startsWith("/__repro/"),
		).join(", "),
	);
	check(
		"worker requests carry no parameter values",
		cfg.requests.every((r) => !r.includes("95")),
		cfg.requests.filter((r) => r.includes("95")).join(", "),
	);
}

async function runRapidEdits() {
	cfg.workerPlans = [
		{ action: "render", delayMs: 700 },
		{ action: "render", delayMs: 40 },
	];
	cfg.defaultWorkerPlan = { action: "render", delayMs: 40 };
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/Rendering/", 5000, "first render in progress");
	await waitForServer(
		() => cfg.workerCalls.length >= 1,
		5000,
		"first render worker started",
	);
	check(
		"working status offers Cancel",
		await cdp.eval(
			`[...document.querySelectorAll("#model-customize-status button")].some((b) => b.textContent.trim() === "Cancel")`,
		),
	);
	await setParam("liner_base_d", "85");
	await sleep(50);
	await setParam("liner_base_d", "80");
	await waitCustomizeStatus("/Ready/", 15000, "final rapid edit settles");
	const state = await customizeDownloadState();
	check(
		"rapid edits settle on the last value",
		state.download === "leaflab-smart_pot_liner_base_d-80.stl" &&
			state.head.includes("liner_base_d=80"),
		JSON.stringify({ download: state.download, head: state.head }),
	);
	const gens = cfg.workerCalls.map((c) => c.generation);
	check(
		"only one render is started per settled value",
		cfg.workerCalls.length === 2 && gens[0] !== gens[1],
		JSON.stringify(gens),
	);
}

async function runInvalidValue() {
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	const cases = [
		["1;cube(5)", "script syntax"],
		["1e999", "non-finite"],
		["12,5", "comma decimal"],
		["", "empty"],
		["200", "above max"],
		["91", "off step"],
	];
	for (const [raw, label] of cases) {
		await setParam("liner_base_d", raw);
		await sleep(80);
		const info = await cdp.eval(`(() => {
			const input = document.getElementById("param-liner_base_d");
			const error = document.getElementById("param-liner_base_d-error");
			const status = document.getElementById("model-customize-status");
			const download = document.getElementById("model-download");
			const reason = document.getElementById("model-download-reason");
			return {
				invalid: input.getAttribute("aria-invalid"),
				described: input.getAttribute("aria-describedby"),
				errorHidden: error.hidden,
				errorText: error.textContent.trim(),
				statusText: status.textContent.trim(),
				downloadDisabled: download.getAttribute("aria-disabled"),
				href: download.getAttribute("href"),
				reason: reason.textContent.trim(),
			};
		})()`);
		check(
			`invalid value "${raw}" (${label}) shows an inline error`,
			info.invalid === "true" &&
				info.described === "param-liner_base_d-error" &&
				!info.errorHidden &&
				info.errorText.length > 0,
			JSON.stringify(info),
		);
		check(
			`invalid value "${raw}" (${label}) disables download and starts no render`,
			info.downloadDisabled === "true" &&
				info.href === null &&
				info.reason.length > 0 &&
				/Fix/.test(info.statusText) &&
				cfg.workerCalls.length === 0,
			JSON.stringify({ disabled: info.downloadDisabled, status: info.statusText, workers: cfg.workerCalls.length }),
		);
	}
}

async function runCancel() {
	cfg.workerPlans = [
		{ action: "render", hold: true },
		{ action: "render", delayMs: 40 },
	];
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/Rendering/", 10000, "render running");
	await waitForServer(
		() => cfg.workerCalls.length >= 1,
		5000,
		"cancel scenario worker started",
	);
	check("Cancel button is shown while rendering", await clickCustomizeButton("Cancel"));
	await waitCustomizeStatus("/cancelled/i", 10000, "cancelled status");
	let state = await customizeDownloadState();
	check(
		"cancel keeps the entered value and disables download",
		state.ariaDisabled === "true" &&
			state.href === null &&
			/cancelled/i.test(state.reason) &&
			(await cdp.eval(`document.getElementById("param-liner_base_d").value`)) === "95",
		JSON.stringify({ ariaDisabled: state.ariaDisabled, href: state.href, reason: state.reason }),
	);
	check(
		"cancelled status offers a Render action",
		(await customizeStatusText()).includes("Render cancelled") &&
			(await clickCustomizeButton("Render")),
	);
	await waitForServer(
		() => cfg.workerCalls.length >= 2,
		5000,
		"Render action starts a worker",
	);
	await waitCustomizeStatus("/Ready/", 15000, "render after cancel");
	state = await customizeDownloadState();
	check(
		"Render after cancel succeeds with the shown value",
		state.download === "leaflab-smart_pot_liner_base_d-95.stl" &&
			/^blob:/.test(state.href || ""),
		JSON.stringify({ href: state.href, download: state.download }),
	);
}

async function runEngineDownloadFail() {
	cfg.workerPlans = [
		{
			action: "fail",
			delayMs: 10,
			error: { kind: "download", message: "The render engine could not be downloaded." },
		},
	];
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/could not be downloaded/i", 10000, "engine download failure");
	let status = await customizeStatusText();
	let state = await customizeDownloadState();
	check(
		"engine download failure has its own message",
		/could not be downloaded/i.test(status) &&
			!/memory/i.test(status) &&
			!/model script/i.test(status),
		status,
	);
	check(
		"engine download failure disables download",
		state.ariaDisabled === "true" && state.href === null,
		JSON.stringify({ disabled: state.ariaDisabled, href: state.href }),
	);
	check("Retry is offered", (await customizeStatusText()).includes("Retry"));
	check("Retry click starts another render", await clickCustomizeButton("Retry"));
	await waitCustomizeStatus("/Ready/", 15000, "retry succeeds");
	state = await customizeDownloadState();
	check(
		"Retry succeeds and updates the download",
		state.download === "leaflab-smart_pot_liner_base_d-95.stl" &&
			/^blob:/.test(state.href || "") &&
			state.ok,
		JSON.stringify({ href: state.href, download: state.download }),
	);
}

async function runOutOfMemory() {
	cfg.workerPlans = [
		{
			action: "fail",
			delayMs: 10,
			error: { kind: "memory", message: "The render ran out of memory." },
		},
	];
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/out of memory/i", 10000, "memory failure");
	const status = await customizeStatusText();
	check(
		"out-of-memory has its own message",
		/out of memory/i.test(status) && !/could not be downloaded/i.test(status) && !/model script/i.test(status),
		status,
	);
	check("out-of-memory offers Reset", await clickCustomizeButton("Reset"));
	await sleep(100);
	const state = await customizeDownloadState();
	check(
		"Reset after memory failure restores defaults",
		state.href === "/models/assets/v1/smart_pot.stl" &&
			state.download === "leaflab-smart_pot.stl" &&
			(await cdp.eval(`document.getElementById("param-liner_base_d").value`)) === "90",
		JSON.stringify({ href: state.href, download: state.download }),
	);
}

async function runScriptError() {
	cfg.workerPlans = [
		{
			action: "fail",
			delayMs: 10,
			error: { kind: "script", message: "The model script could not be rendered for these values." },
		},
	];
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/model script could not be rendered/i", 10000, "script failure");
	const status = await customizeStatusText();
	check(
		"script error has its own message",
		/model script could not be rendered/i.test(status) &&
			!/could not be downloaded/i.test(status) &&
			!/memory/i.test(status),
		status,
	);
	check("script error offers Retry", status.includes("Retry"));
	const state = await customizeDownloadState();
	check(
		"script error disables download",
		state.ariaDisabled === "true" && state.href === null,
		JSON.stringify({ disabled: state.ariaDisabled, href: state.href }),
	);
}

async function runSwitchModelWhileRendering() {
	cfg.workerPlans = [
		{ action: "render", hold: true },
		{ action: "render", delayMs: 40 },
	];
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/Rendering/", 10000, "smart_pot render running");
	await waitForServer(
		() => cfg.workerCalls.length >= 1,
		5000,
		"smart_pot render worker started",
	);
	await navigateTo("/models/mux_box");
	await waitReady("mux_box");
	let state = await customizeDownloadState();
	check(
		"switching models shows the new model's default download",
		state.href === "/models/assets/v1/mux_box.stl" &&
			state.download === "leaflab-mux_box.stl" &&
			(await cdp.eval(`document.getElementById("param-mux_board_l").value`)) === "31.5",
		JSON.stringify({ href: state.href, download: state.download }),
	);
	await setParam("mux_board_l", "34.5");
	await waitCustomizeStatus("/Ready/", 15000, "mux_box render after switch");
	state = await customizeDownloadState();
	check(
		"rendering the new model is unaffected by the abandoned render",
		state.download === "leaflab-mux_box_mux_board_l-34.5.stl" &&
			state.head.includes("mux_board_l=34.5"),
		JSON.stringify({ download: state.download, head: state.head }),
	);
}

async function runThemeScenario(theme, label) {
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");
	await cdp.eval(`document.documentElement.setAttribute("data-theme", ${JSON.stringify(theme)})`);
	await sleep(200);
	await setParam("liner_base_d", "95");
	await waitCustomizeStatus("/Ready/", 15000, `${label} customized render`);
	const state = await customizeDownloadState();
	check(
		`${label}: customized download is available`,
		state.download === "leaflab-smart_pot_liner_base_d-95.stl" && /^blob:/.test(state.href || ""),
		JSON.stringify({ href: state.href, download: state.download }),
	);
	const style = await cdp.eval(`(() => {
		const section = document.querySelector("[data-model-customizer]");
		const status = document.getElementById("model-customize-status");
		const r = section.getBoundingClientRect();
		return {
			theme: document.documentElement.getAttribute("data-theme"),
			bg: getComputedStyle(document.documentElement).getPropertyValue("--color-base-100").trim(),
			statusColor: getComputedStyle(status).color,
			sectionWidth: r.width,
			sectionHeight: r.height,
		};
	})()`);
	check(
		`${label}: theme applies to the customizer`,
		style.theme === theme && style.bg.length > 0 && style.sectionWidth > 0 && style.sectionHeight > 0,
		JSON.stringify(style),
	);
	const rect = await cdp.eval(`(() => {
		const r = document.querySelector("[data-model-customizer]").getBoundingClientRect();
		return { x: r.x, y: r.y, width: r.width, height: r.height };
	})()`);
	const shot = await screenshot(rect, `${label}.png`);
	check(`${label}: screenshot captured`, shot.hash.length === 64, shot.saved);
}

// ---- scenarios -------------------------------------------------------------------
async function runNormal() {
	await navigateTo("/models/smart_pot");
	await waitReady("smart_pot");

	check(
		"size text shows the bounding box size in mm",
		(await cdp.eval(
			`document.getElementById("model-viewer-size").textContent`,
		)) === expectedSize("smart_pot"),
		await cdp.eval(`document.getElementById("model-viewer-size").textContent`),
	);
	check(
		"loading status is hidden once ready",
		await cdp.eval(
			`document.getElementById("model-viewer-status").hidden === true`,
		),
	);
	check(
		"viewer mount is visible with a sized canvas",
		await cdp.eval(`(()=>{
			const v = document.getElementById("model-viewer");
			const c = document.querySelector("#model-viewer-canvas canvas");
			if (!v || !c) return false;
			const vr = v.getBoundingClientRect();
			const cr = c.getBoundingClientRect();
			return !v.hidden && vr.width > 0 && vr.height > 0 && cr.width > 100 && cr.height > 100;
		})()`),
	);
	check(
		"Reset view button is visible",
		await cdp.eval(`(()=>{
			const e = document.getElementById("model-viewer-reset");
			return !e.hidden && !document.getElementById("model-viewer-reset-wrap").hidden && e.getBoundingClientRect().width > 0;
		})()`),
	);
	check(
		"server fallback stays hidden while the viewer runs",
		await cdp.eval(
			`document.getElementById("model-viewer-fallback").hidden === true`,
		),
	);
	check(
		"inline error stays hidden while the viewer runs",
		await cdp.eval(
			`document.getElementById("model-viewer-error-wrap").hidden === true`,
		),
	);
	await checkDownload("smart_pot", "normal");

	const rect = await canvasRect();
	const light = await screenshot(rect, "normal-light.png");

	await mouseDrag(rect, { button: "left", buttons: 1, dx: -90, dy: 45 });
	await sleep(300);
	const rotated = await screenshotHash(rect);
	check("orbit (mouse drag) changes the view", rotated !== light.hash);

	await mouseWheel(rect, -240);
	await sleep(300);
	const zoomed = await screenshotHash(rect);
	check("zoom (mouse wheel) changes the view", zoomed !== rotated);

	await mouseDrag(rect, { button: "right", buttons: 2, dx: 60, dy: -40 });
	await sleep(300);
	const panned = await screenshotHash(rect);
	check("pan (right drag) changes the view", panned !== zoomed);

	await cdp.eval(`document.getElementById("model-viewer-reset").click()`);
	await sleep(400);
	const reset = await screenshotHash(rect);
	check("Reset view restores the framed start view", reset === light.hash, reset === light.hash ? "" : "hash differs");

	const lightVar = await cdp.eval(
		`getComputedStyle(document.documentElement).getPropertyValue("--color-base-100").trim()`,
	);
	await cdp.eval(
		`document.documentElement.setAttribute("data-theme", "dark")`,
	);
	await sleep(400);
	const darkVar = await cdp.eval(
		`getComputedStyle(document.documentElement).getPropertyValue("--color-base-100").trim()`,
	);
	check(
		"theme switch changes the daisyUI colour variables",
		lightVar !== darkVar && darkVar.length > 0,
		`${lightVar} -> ${darkVar}`,
	);
	const dark = await screenshot(rect, "normal-dark.png");
	check("colours update when data-theme changes", dark.hash !== light.hash);
	await cdp.eval(
		`document.documentElement.setAttribute("data-theme", "light")`,
	);
	await sleep(300);

	const badRequests = cfg.requests.filter(
		(r) =>
			(!r.startsWith("/models") && r !== "/favicon.ico") ||
			/wasm|worker|openscad/i.test(r),
	);
	check(
		"only same-origin LeafLab assets requested; no wasm, worker or openscad",
		badRequests.length === 0,
		badRequests.join(", "),
	);
	console.log(`screenshots: ${light.saved} ${dark.saved}`);
}

async function runNoWebgl() {
	const { identifier } = await cdp.send("Page.addScriptToEvaluateOnNewDocument", {
		source: `(() => {
			const orig = HTMLCanvasElement.prototype.getContext;
			HTMLCanvasElement.prototype.getContext = function(type, ...rest) {
				if (typeof type === "string" && /webgl/i.test(type)) return null;
				return orig.call(this, type, ...rest);
			};
		})();`,
	});
	try {
		await navigateTo("/models/smart_pot");
		const text = await waitErrorText();
		check(
			"no-WebGL shows a plain-language inline error",
			/not available|3D preview/i.test(text) && !/LeafLab was updated/i.test(text),
			text,
		);
		check(
			"no-WebGL hides the canvas and loading status",
			await cdp.eval(`(()=>{
				const c = document.getElementById("model-viewer-canvas");
				return c.hidden === true && document.getElementById("model-viewer-status").hidden === true;
			})()`),
		);
		check(
			"error sits in place of the canvas inside the visible viewer",
			await cdp.eval(`(()=>{
				const v = document.getElementById("model-viewer");
				const w = document.getElementById("model-viewer-error-wrap");
				return !v.hidden && v.getBoundingClientRect().height > 0 && !w.hidden && w.getBoundingClientRect().height > 0;
			})()`),
		);
		await checkDownload("smart_pot", "no-webgl");
		await setParam("liner_base_d", "95");
		await waitCustomizeStatus("/Ready/", 15000, "customize ready without WebGL");
		const state = await customizeDownloadState();
		check(
			"no-WebGL: customized download still works",
			state.download === "leaflab-smart_pot_liner_base_d-95.stl" &&
				/^blob:/.test(state.href || "") &&
				state.ok &&
				state.head.includes("liner_base_d=95"),
			JSON.stringify({ href: state.href, download: state.download, head: state.head }),
		);
	} finally {
		await cdp.send("Page.removeScriptToEvaluateOnNewDocument", { identifier });
	}
}

async function runModuleLoadFail() {
	cfg.failThree = true;
	await navigateTo("/models/smart_pot");
	const threeFailText = await waitErrorText();
	check(
		"three.js load failure shows the same message as the fallback",
		threeFailText.includes(FALLBACK_MESSAGE),
		threeFailText,
	);
	check(
		"three.js load failure hides the canvas",
		await cdp.eval(
			`document.getElementById("model-viewer-canvas").hidden === true`,
		),
	);
	await checkDownload("smart_pot", "module-fail (three.js)");

	cfg.failThree = false;
	cfg.failViewer = true;
	await navigateTo("/models/alpha");
	await waitFor(
		`(()=>{const f=document.getElementById("model-viewer-fallback"); return !!f && !f.hidden && f.getBoundingClientRect().height > 0;})()`,
		15000,
		"server-rendered fallback to show when model_viewer.js fails",
	);
	const fallbackText = await cdp.eval(
		`document.getElementById("model-viewer-fallback").textContent.trim()`,
	);
	check(
		"viewer module failure leaves the server-rendered fallback visible",
		fallbackText.includes(FALLBACK_MESSAGE),
		fallbackText,
	);
	check(
		"viewer mount stays hidden when the module never runs",
		await cdp.eval(`document.getElementById("model-viewer").hidden === true`),
	);
	await checkDownload("alpha", "module-fail (model_viewer.js)");
	cfg.failViewer = false;
}

async function runStaleVersion() {
	cfg.staleStl = true;
	const before = cfg.pageLoads["/models/smart_pot"] || 0;
	await navigateTo("/models/smart_pot");
	const text = await waitErrorText();
	check("outdated asset 404 says LeafLab was updated", /LeafLab was updated/.test(text), text);
	const button = await cdp.eval(`(()=>{
		const e = document.getElementById("model-viewer-error");
		const b = [...e.querySelectorAll("button")].find((x) => /reload/i.test(x.textContent));
		if (!b) return null;
		const r = b.getBoundingClientRect();
		return {text: b.textContent.trim(), visible: r.width > 0 && r.height > 0};
	})()`);
	check(
		"outdated asset error has a visible Reload button",
		!!button && button.visible && /reload/i.test(button.text),
		button ? button.text : "missing",
	);
	await checkDownload("smart_pot", "stale-version", { expectFetch: false });
	cfg.staleStl = false;
	if (button) {
		await cdp.eval(`(()=>{
			const e = document.getElementById("model-viewer-error");
			const b = [...e.querySelectorAll("button")].find((x) => /reload/i.test(x.textContent));
			b.click();
		})()`);
		await waitForServer(
			() => (cfg.pageLoads["/models/smart_pot"] || 0) > before,
			15000,
			"Reload button to reload the page",
		);
		check(
			"Reload button reloads the page",
			(cfg.pageLoads["/models/smart_pot"] || 0) > before,
			String(cfg.pageLoads["/models/smart_pot"]),
		);
	}
}

async function runSwitchWhileLoading() {
	const hold = holdStlFor("alpha");
	await navigateTo("/models/alpha");
	await Promise.race([
		hold.arrived,
		sleep(15000).then(() => {
			throw new Error("alpha STL request never arrived");
		}),
	]);
	check(
		"alpha page download link points at alpha while loading",
		(await cdp.eval(
			`document.getElementById("model-download").getAttribute("href")`,
		)) === "/models/assets/v1/alpha.stl",
	);

	await navigateTo("/models/beta");
	await waitReady("beta");
	check(
		"beta preview shows beta's size",
		(await cdp.eval(
			`document.getElementById("model-viewer-size").textContent`,
		)) === expectedSize("beta"),
	);
	check(
		"beta download link points at beta",
		(await cdp.eval(
			`document.getElementById("model-download").getAttribute("href")`,
		)) === "/models/assets/v1/beta.stl",
	);

	releaseHeld();
	await sleep(800);
	const sizeAfter = await cdp.eval(
		`document.getElementById("model-viewer-size").textContent`,
	);
	const hrefAfter = await cdp.eval(
		`document.getElementById("model-download").getAttribute("href")`,
	);
	check(
		"late alpha response does not replace beta's preview",
		sizeAfter === expectedSize("beta"),
		sizeAfter,
	);
	check(
		"late alpha response does not change beta's download",
		hrefAfter === "/models/assets/v1/beta.stl",
		hrefAfter,
	);

	await cdp.eval(`history.back()`);
	await waitFor(
		`location.pathname === "/models/alpha" && document.readyState === "complete"`,
		15000,
		"back to alpha",
	);
	await waitReady("alpha");
	check(
		"restored alpha page shows alpha's own preview",
		(await cdp.eval(
			`document.getElementById("model-viewer-size").textContent`,
		)) === expectedSize("alpha"),
	);
	check(
		"restored alpha page download link points at alpha",
		(await cdp.eval(
			`document.getElementById("model-download").getAttribute("href")`,
		)) === "/models/assets/v1/alpha.stl",
	);
}

async function runPhoneWidth() {
	await cdp.send("Emulation.setDeviceMetricsOverride", {
		width: 375,
		height: 667,
		deviceScaleFactor: 2,
		mobile: true,
	});
	try {
		await navigateTo("/models/smart_pot");
		await waitReady("smart_pot");
		const r1 = await canvasRect();
		check(
			"canvas fits the phone width and stays usable",
			r1.hostWidth <= 375 &&
				r1.hostWidth >= 200 &&
				r1.width <= 375 &&
				r1.width >= 200,
			JSON.stringify(r1),
		);
		check(
			"canvas height is bounded so the page can scroll past it",
			r1.hostHeight >= 150 && r1.hostHeight <= 420,
			String(r1.hostHeight),
		);
		const customizer = await cdp.eval(`(()=>{
			const s = document.querySelector("[data-model-customizer]");
			const input = document.getElementById("param-liner_base_d");
			if (!s || !input) return {missing: true};
			const sr = s.getBoundingClientRect();
			const ir = input.getBoundingClientRect();
			return {
				sectionRight: sr.right,
				sectionWidth: sr.width,
				inputVisible: ir.width > 0 && ir.height > 0 && ir.right <= window.innerWidth + 1,
				scrollWidth: document.documentElement.scrollWidth,
				innerWidth: window.innerWidth,
			};
		})()`);
		check(
			"customizer controls fit the phone width without horizontal scroll",
			!customizer.missing &&
				customizer.sectionWidth > 0 &&
				customizer.sectionRight <= customizer.innerWidth + 1 &&
				customizer.inputVisible &&
				customizer.scrollWidth <= customizer.innerWidth + 1,
			JSON.stringify(customizer),
		);
		const scroll = await cdp.eval(`(()=>{
			const before = window.scrollY;
			window.scrollTo(0, 500);
			const after = window.scrollY;
			return {before, after, scrollHeight: document.documentElement.scrollHeight, innerHeight: window.innerHeight};
		})()`);
		check(
			"page scrolls past the preview at phone width",
			scroll.scrollHeight > scroll.innerHeight && scroll.after > 0,
			JSON.stringify(scroll),
		);
		await cdp.eval(`window.scrollTo(0, 0)`);
		const shot = await screenshot(r1, "phone-width.png");
		check("phone-width screenshot captured", shot.hash.length === 64, shot.saved);

		await cdp.send("Emulation.setDeviceMetricsOverride", {
			width: 320,
			height: 667,
			deviceScaleFactor: 2,
			mobile: true,
		});
		await sleep(400);
		const r2 = await canvasRect();
		check(
			"canvas resizes with its container",
			r2.width <= 320 && r2.width < r1.width,
			`${r1.width} -> ${r2.width}`,
		);
	} finally {
		await cdp.send("Emulation.clearDeviceMetricsOverride");
	}
}

// ---- main ------------------------------------------------------------------------
async function main() {
	await new Promise((r) => server.listen(0, "127.0.0.1", r));
	serverPort = server.address().port;
	const devtoolsPort = 9300 + Math.floor(Math.random() * 400);
	const userDir = mkdtempSync(join(tmpdir(), "model-viewer-repro-"));
	let session = null;
	let exitCode = 1;
	try {
		session = await connectChrome(devtoolsPort, userDir);
		cdp = session;
		await cdp.send("Page.enable");
		await cdp.send("Runtime.enable");
		await cdp.send("Network.enable");
		await cdp.send("Network.setCacheDisabled", { cacheDisabled: true });
		console.log(`scenario ${scenario} on port ${serverPort}, Chrome ${devtoolsPort}`);
		const runners = {
			normal: runNormal,
			"no-webgl": runNoWebgl,
			"module-load-fail": runModuleLoadFail,
			"stale-version": runStaleVersion,
			"switch-while-loading": runSwitchWhileLoading,
			"phone-width": runPhoneWidth,
			"edit-render-download": runEditRenderDownload,
			"rapid-edits": runRapidEdits,
			"invalid-value": runInvalidValue,
			cancel: runCancel,
			"engine-download-fail": runEngineDownloadFail,
			"out-of-memory": runOutOfMemory,
			"script-error": runScriptError,
			"switch-model-while-rendering": runSwitchModelWhileRendering,
			"light-theme": () => runThemeScenario("light", "light-theme"),
			"night-theme": () => runThemeScenario("dark", "night-theme"),
		};
		await runners[scenario]();
		const failed = results.filter((r) => !r.ok);
		console.log(`\n${scenario}: ${results.length - failed.length}/${results.length} checks passed`);
		if (pageErrors.length > 0 && failed.length > 0) {
			console.log(`page errors:\n  ${pageErrors.join("\n  ")}`);
		}
		exitCode = failed.length === 0 ? 0 : 1;
	} catch (err) {
		console.error(`FAIL  harness error: ${err.message}`);
		if (pageErrors.length > 0) {
			console.error(`page errors:\n  ${pageErrors.join("\n  ")}`);
		}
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
