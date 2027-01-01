// SPDX-License-Identifier: GPL-3.0-or-later
//
// Module web worker that renders one LeafLab model with the OpenSCAD web
// build. Each request gets a fresh engine instance and returns STL bytes as a
// transferable. See model_renderer.js for the main-thread side.

export const SPDX_LICENSE = "GPL-3.0-or-later";

const PARAMETER_EPSILON = 1e-6;
const OUTPUT_PATH = "/out.stl";
const SAFE_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;
const NUMBER_TEXT = /^-?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/;

const MESSAGES = {
	download: "The model could not be downloaded.",
	outdated: "LeafLab was updated. Reload the page.",
	memory: "The render ran out of memory.",
	script: "The model could not be rendered.",
};

// formatParameterValue renders a validated finite number for OpenSCAD's -D
// argument, never from raw user text.
export function formatParameterValue(value) {
	if (typeof value !== "number" || !Number.isFinite(value)) {
		throw new RangeError("parameter value must be a finite number");
	}
	const text = String(value);
	if (!NUMBER_TEXT.test(text)) {
		throw new RangeError("parameter value is not a plain number");
	}
	return text;
}

function parameterError(message) {
	return {
		ok: false,
		error: { kind: "script", message },
	};
}

// buildRenderArguments re-validates the incoming values against the bundle's
// declared parameters before building the OpenSCAD command line.
export function buildRenderArguments(bundle, values) {
	const parameters = Array.isArray(bundle?.parameters) ? bundle.parameters : [];
	const byName = new Map();
	for (const param of parameters) {
		if (!param || typeof param.name !== "string" || !SAFE_NAME.test(param.name)) {
			return parameterError("invalid parameter declaration in bundle");
		}
		byName.set(param.name, param);
	}

	const supplied = values && typeof values === "object" ? values : {};
	const defines = [];
	for (const [name, value] of Object.entries(supplied)) {
		if (!SAFE_NAME.test(name)) {
			return parameterError("invalid parameter name");
		}
		const param = byName.get(name);
		if (!param) {
			return parameterError(`unknown parameter ${name}`);
		}
		if (typeof value !== "number" || !Number.isFinite(value)) {
			return parameterError(`parameter ${name} must be a finite number`);
		}
		const min = Number(param.min);
		const max = Number(param.max);
		const step = Number(param.step);
		const defaultValue = Number(param.default);
		if (!Number.isFinite(min) || !Number.isFinite(max) || value < min - PARAMETER_EPSILON || value > max + PARAMETER_EPSILON) {
			return parameterError(`parameter ${name} is outside its bounds`);
		}
		if (Number.isFinite(step) && step > 0) {
			const steps = (value - min) / step;
			if (Math.abs(steps - Math.round(steps)) > PARAMETER_EPSILON) {
				return parameterError(`parameter ${name} is not on its step`);
			}
		}
		if (Number.isFinite(defaultValue) && Math.abs(value - defaultValue) <= PARAMETER_EPSILON) {
			continue;
		}
		defines.push(`-D${name}=${formatParameterValue(value)}`);
	}

	if (typeof bundle?.main !== "string" || bundle.main.length === 0) {
		return parameterError("bundle has no main script");
	}
	const args = ["-o", OUTPUT_PATH, "--export-format=stl", ...defines, "/" + bundle.main.replace(/^\/+/, "")];
	return { ok: true, args };
}

// isValidSTL accepts a binary or ASCII STL and rejects empty or truncated data.
export function isValidSTL(bytes) {
	if (!bytes || bytes.length === 0) {
		return false;
	}
	if (bytes.length >= 84) {
		const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
		const triangles = view.getUint32(80, true);
		if (bytes.length === 84 + triangles * 50) {
			return true;
		}
	}
	const head = new TextDecoder()
		.decode(bytes.subarray(0, Math.min(512, bytes.length)))
		.trimStart()
		.toLowerCase();
	return head.startsWith("solid") && head.includes("facet");
}

export function classifyEngineFailure(error) {
	const text = `${error?.name ?? ""} ${error?.message ?? ""} ${error?.stack ?? ""}`;
	if (error instanceof RangeError || /out of memory|OOM|cannot enlarge memory|array buffer allocation|aborted\(/i.test(text)) {
		return { kind: "memory", message: MESSAGES.memory };
	}
	return { kind: "script", message: MESSAGES.script };
}

function statusError(status, what) {
	if (status === 404) {
		return { kind: "outdated", message: MESSAGES.outdated, detail: `${what} returned 404` };
	}
	return { kind: "download", message: MESSAGES.download, detail: `${what} returned HTTP ${status}` };
}

function fetchFailure(error, what) {
	return {
		error: {
			kind: "download",
			message: MESSAGES.download,
			detail: `${what}: ${error?.message ?? error}`,
		},
	};
}

async function fetchAsset(fetchImpl, url, what, expectType) {
	let response;
	try {
		response = await fetchImpl(url, { credentials: "same-origin" });
	} catch (error) {
		return fetchFailure(error, what);
	}
	if (response.redirected) {
		return { error: { kind: "download", message: MESSAGES.download, detail: `${what} redirected (sign-in)` } };
	}
	if (!response.ok) {
		return { error: statusError(response.status, what) };
	}
	const contentType = (response.headers?.get?.("content-type") ?? "").toLowerCase();
	if (expectType && contentType && !contentType.includes(expectType)) {
		return { error: { kind: "download", message: MESSAGES.download, detail: `${what} had unexpected type ${contentType}` } };
	}
	return { response };
}

function ensureDir(FS, dir) {
	const parts = dir.split("/").filter(Boolean);
	let current = "";
	for (const part of parts) {
		current += "/" + part;
		try {
			FS.mkdir(current);
		} catch (_) {
			// Already exists.
		}
	}
}

function writeBundleFiles(FS, bundle) {
	const files = bundle?.files && typeof bundle.files === "object" ? bundle.files : {};
	for (const [path, text] of Object.entries(files)) {
		if (typeof text !== "string" || typeof path !== "string" || path.length === 0) {
			continue;
		}
		const clean = path.replace(/^\/+/, "");
		const slash = clean.lastIndexOf("/");
		if (slash > 0) {
			ensureDir(FS, clean.slice(0, slash));
		}
		FS.writeFile("/" + clean, text);
	}
}

function scriptErrorFromEngine(stderr) {
	if (stderr.length > 0) {
		console.error("openscad stderr:\n" + stderr.join("\n"));
	}
	return { kind: "script", message: MESSAGES.script };
}

async function renderBundle(bundle, args, engineBaseUrl, fetchImpl) {
	const jsUrl = new URL("openscad.js", engineBaseUrl).href;
	const wasmUrl = new URL("openscad.wasm", engineBaseUrl).href;

	for (const [url, what] of [
		[jsUrl, "openscad.js"],
		[wasmUrl, "openscad.wasm"],
	]) {
		const checked = await fetchAsset(fetchImpl, url, what, "");
		if (checked.error) {
			return checked;
		}
	}

	let OpenSCAD;
	try {
		const module = await import(jsUrl);
		OpenSCAD = module.default ?? module;
	} catch (error) {
		console.error("openscad engine import failed:", error);
		return { error: { kind: "download", message: MESSAGES.download, detail: String(error?.message ?? error) } };
	}

	const stderr = [];
	const log = (...items) => console.log(...items);
	const logError = (...items) => stderr.push(items.map(String).join(" "));

	let engine;
	try {
		engine = await OpenSCAD({
			noInitialRun: true,
			print: log,
			printErr: logError,
			locateFile: (path) => new URL(path, engineBaseUrl).href,
		});
	} catch (error) {
		return { error: classifyEngineFailure(error) };
	}

	const FS = engine?.FS;
	if (!FS) {
		return { error: { kind: "script", message: MESSAGES.script } };
	}

	let exitCode;
	try {
		writeBundleFiles(FS, bundle);
		exitCode = engine.callMain(args);
	} catch (error) {
		const classified = classifyEngineFailure(error);
		if (classified.kind === "script") {
			return { error: scriptErrorFromEngine(stderr) };
		}
		return { error: classified };
	}

	if (exitCode !== 0) {
		return { error: scriptErrorFromEngine(stderr) };
	}

	let bytes;
	try {
		bytes = FS.readFile(OUTPUT_PATH);
	} catch (error) {
		return { error: { kind: "script", message: MESSAGES.script, detail: String(error?.message ?? error) } };
	}
	if (!isValidSTL(bytes)) {
		return { error: { kind: "script", message: MESSAGES.script, detail: "empty or invalid STL" } };
	}
	const buffer = new Uint8Array(bytes).buffer;
	return { ok: true, stl: buffer };
}

// handleRenderRequest runs one render request and returns the result payload.
export async function handleRenderRequest(message, deps = {}) {
	const fetchImpl = deps.fetch ?? ((...args) => fetch(...args));
	const base = deps.locationHref ?? globalThis.self?.location?.href;
	const assetBase = new URL(message.assetBase, base).href;
	const bundleUrl = new URL(`${message.modelId}.scad.json`, assetBase).href;

	const bundleResponse = await fetchAsset(fetchImpl, bundleUrl, "model script bundle", "json");
	if (bundleResponse.error) {
		return { ok: false, error: bundleResponse.error };
	}
	let bundle;
	try {
		bundle = await bundleResponse.response.json();
	} catch (error) {
		return { ok: false, error: { kind: "download", message: MESSAGES.download, detail: String(error?.message ?? error) } };
	}

	const argResult = buildRenderArguments(bundle, message.values);
	if (!argResult.ok) {
		return { ok: false, error: argResult.error };
	}

	const result = await renderBundle(bundle, argResult.args, assetBase, fetchImpl);
	if (result.error) {
		return { ok: false, error: result.error };
	}
	return { ok: true, stl: result.stl };
}

if (typeof self !== "undefined" && typeof self.postMessage === "function") {
	self.onmessage = async (event) => {
		const message = event.data ?? {};
		const generation = message.generation;
		let result;
		try {
			result = await handleRenderRequest(message);
		} catch (error) {
			result = { ok: false, error: classifyEngineFailure(error) };
		}
		if (result.ok) {
			self.postMessage({ type: "result", generation, ok: true, stl: result.stl }, [result.stl]);
		} else {
			self.postMessage({ type: "result", generation, ok: false, error: result.error });
		}
	};
}
