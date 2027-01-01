// Real-engine render test: runs openscad_worker.js's handleRenderRequest
// against the pinned OpenSCAD web build (openscad.js/.wasm) and the real
// .scad.json bundles the asset registry serves. Node has no fetch for file
// URLs and the web build fetches its wasm through fetch, so the shipped files
// are served through a small file:// fetch shim.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { handleRenderRequest, isValidSTL } from "./openscad_worker.js";

const workDir = process.env.WORK_DIR;
if (!workDir) {
	console.error("real_engine_test: WORK_DIR must be set");
	process.exit(1);
}

const assetsDir = path.join(workDir, "assets");
const stlsDir = path.join(workDir, "stls");

const CONTENT_TYPES = {
	".js": "text/javascript; charset=utf-8",
	".wasm": "application/wasm",
	".json": "application/json; charset=utf-8",
};

async function fileFetch(input) {
	const url = typeof input === "string" ? input : (input?.url ?? String(input));
	if (!url.startsWith("file://")) {
		return new Response(null, { status: 404 });
	}
	let filePath;
	try {
		filePath = fileURLToPath(new URL(url));
	} catch {
		return new Response(null, { status: 404 });
	}
	let data;
	try {
		data = fs.readFileSync(filePath);
	} catch {
		return new Response(null, { status: 404, headers: { "content-type": "text/plain" } });
	}
	const type = CONTENT_TYPES[path.extname(filePath)] ?? "application/octet-stream";
	return new Response(data, { status: 200, headers: { "content-type": type } });
}

// The OpenSCAD module fetches openscad.wasm through the global fetch.
globalThis.fetch = fileFetch;

const assetBase = pathToFileURL(assetsDir).href + "/";
const locationHref = pathToFileURL(path.join(workDir, "page.html")).href;
const deps = { fetch: fileFetch, locationHref };

function pickNonDefault(param) {
	const decimals = (String(param.step).split(".")[1] ?? "").length;
	const round = (n) => Number(n.toFixed(decimals));
	const candidates = [param.min, param.max, round(param.default + param.step), round(param.default - param.step)];
	for (const value of candidates) {
		if (!Number.isFinite(value) || value === param.default) continue;
		if (value < param.min - 1e-9 || value > param.max + 1e-9) continue;
		const steps = (value - param.min) / param.step;
		if (Math.abs(steps - Math.round(steps)) > 1e-6) continue;
		return value;
	}
	throw new Error(`parameter ${param.name} has no non-default value on its step within bounds`);
}

const modelIds = fs
	.readdirSync(assetsDir)
	.filter((name) => name.endsWith(".scad.json"))
	.map((name) => name.slice(0, -".scad.json".length))
	.sort();
assert.ok(modelIds.length > 0, "no bundles to render");
assert.ok(modelIds.includes("smart_pot"), "smart_pot bundle missing");
assert.ok(modelIds.includes("carrier_body"), "carrier_body bundle missing");

const report = [];
let parameterModels = 0;

for (const id of modelIds) {
	const bundle = JSON.parse(fs.readFileSync(path.join(assetsDir, `${id}.scad.json`), "utf8"));
	const parameters = Array.isArray(bundle.parameters) ? bundle.parameters : [];
	const defaults = {};
	for (const param of parameters) {
		defaults[param.name] = param.default;
	}

	const defaultStart = Date.now();
	const defaultResult = await handleRenderRequest(
		{ type: "render", modelId: id, assetBase, values: defaults },
		deps,
	);
	const defaultMs = Date.now() - defaultStart;
	assert.equal(
		defaultResult.ok,
		true,
		`${id}: default render failed: ${JSON.stringify(defaultResult.error)}`,
	);
	assert.ok(isValidSTL(new Uint8Array(defaultResult.stl)), `${id}: default render STL is invalid`);

	const gotDefault = Buffer.from(defaultResult.stl);
	const wantDefault = fs.readFileSync(path.join(stlsDir, `${id}.stl`));
	assert.ok(
		gotDefault.equals(wantDefault),
		`${id}: default render (${gotDefault.length} bytes) differs from packaged default STL (${wantDefault.length} bytes)`,
	);

	let chosen = null;
	if (parameters.length > 0) {
		parameterModels += 1;
		for (const param of parameters) {
			const value = pickNonDefault(param);
			const values = { ...defaults, [param.name]: value };
			const altStart = Date.now();
			const altResult = await handleRenderRequest(
				{ type: "render", modelId: id, assetBase, values },
				deps,
			);
			const altMs = Date.now() - altStart;
			assert.equal(
				altResult.ok,
				true,
				`${id}: non-default render (${param.name}=${value}) failed: ${JSON.stringify(altResult.error)}`,
			);
			assert.ok(
				isValidSTL(new Uint8Array(altResult.stl)),
				`${id}: non-default render (${param.name}=${value}) STL is invalid`,
			);
			const alt = Buffer.from(altResult.stl);
			if (!alt.equals(gotDefault)) {
				chosen = { param: param.name, value, altMs, bytes: alt.length };
				break;
			}
		}
		assert.ok(chosen, `${id}: no parameter's non-default value changed the STL geometry`);
	}

	report.push({ id, defaultMs, bytes: gotDefault.length, ...(chosen ?? {}) });
}

for (const entry of report) {
	const detail =
		entry.param === undefined
			? "no parameters"
			: `${entry.param}=${entry.value} -> ${entry.bytes} bytes in ${entry.altMs} ms`;
	console.log(`real_engine_test: ${entry.id}: default ${entry.bytes} B in ${entry.defaultMs} ms; ${detail}`);
}
console.log(
	`real_engine_test: rendered defaults for all ${modelIds.length} models and a non-default value for all ${parameterModels} parameterised models with the pinned web engine`,
);
