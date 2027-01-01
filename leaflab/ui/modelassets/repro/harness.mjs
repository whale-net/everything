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
];

const scenario = process.argv[2];
if (!SCENARIOS.includes(scenario)) {
	console.error(`scenario must be one of ${SCENARIOS.join(", ")}`);
	process.exit(2);
}

const ENV_PATHS = {
	MODEL_VIEWER_REPRO_HARNESS: process.env.MODEL_VIEWER_REPRO_HARNESS,
	MODEL_VIEWER_JS: process.env.MODEL_VIEWER_JS,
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
	"default-src 'self'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self' data: blob:";
const FILLER = "<p>Filler content below the preview.</p>".repeat(40);

// ---- fake STL models ---------------------------------------------------------
const MODELS = {
	smart_pot: { name: "Smart pot", dims: [42, 30, 12] },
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

const staticAssets = {
	"/models/assets/v1/model_viewer.js": [
		readFileSync(ENV_PATHS.MODEL_VIEWER_JS),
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
	return PAGE_HTML
		.replaceAll("__DOWNLOAD_HREF__", stlURL)
		.replaceAll("__DOWNLOAD_NAME__", `leaflab-${id}.stl`)
		.replaceAll("__STL_URL__", stlURL)
		.replaceAll("__MODEL_NAME__", model.name)
		.replaceAll("__FILLER__", FILLER)
		.replaceAll("__VIEWER_URL__", "/models/assets/v1/model_viewer.js");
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
