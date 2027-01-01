// Node tests for openscad_worker.js argument validation, STL checks, failure
// classification, and fetch/error handling with an injected fetch.
import assert from "node:assert/strict";
import {
	buildRenderArguments,
	classifyEngineFailure,
	formatParameterValue,
	handleRenderRequest,
	isValidSTL,
} from "./openscad_worker.js";

const tests = [];
const test = (name, fn) => tests.push([name, fn]);

const ASSET_BASE = "http://localhost/models/assets/v1/";
const LOCATION = "http://localhost/models/smart_pot";

const validBundle = {
	main: "smart_pot/smart_pot.scad",
	files: { "smart_pot/smart_pot.scad": "cube([10, 10, 10]);" },
	parameters: [
		{
			name: "liner_base_d",
			label: "Liner diameter",
			measure: "",
			unit: "mm",
			default: 90,
			min: 10,
			max: 200,
			step: 0.5,
			mates: [],
		},
	],
};

function response({ status = 200, ok = status >= 200 && status < 300, redirected = false, contentType = "application/json", body = validBundle, failJson = false } = {}) {
	return {
		status,
		ok,
		redirected,
		headers: { get: (name) => (name.toLowerCase() === "content-type" ? contentType : null) },
		json: async () => {
			if (failJson) {
				throw new SyntaxError("bad json");
			}
			return body;
		},
	};
}

test("formatParameterValue formats finite numbers from the number", () => {
	assert.equal(formatParameterValue(90), "90");
	assert.equal(formatParameterValue(12.5), "12.5");
	assert.equal(formatParameterValue(-0.25), "-0.25");
	assert.equal(formatParameterValue(1e-7), "1e-7");
	for (const bad of [NaN, Infinity, -Infinity, 1e999, "12;cube(5)", "1", null, undefined]) {
		assert.throws(() => formatParameterValue(bad), RangeError, String(bad));
	}
});

test("buildRenderArguments emits one -D per non-default value and skips defaults", () => {
	const result = buildRenderArguments(validBundle, { liner_base_d: 95.5 });
	assert.equal(result.ok, true);
	assert.deepEqual(result.args, [
		"-o",
		"/out.stl",
		"--export-format=stl",
		"-Dliner_base_d=95.5",
		"/smart_pot/smart_pot.scad",
	]);

	const defaulted = buildRenderArguments(validBundle, { liner_base_d: 90 });
	assert.equal(defaulted.ok, true);
	assert.deepEqual(defaulted.args, ["-o", "/out.stl", "--export-format=stl", "/smart_pot/smart_pot.scad"]);

	const empty = buildRenderArguments(validBundle, {});
	assert.equal(empty.ok, true);
	assert.equal(empty.args.some((arg) => arg.startsWith("-D")), false);
});

test("buildRenderArguments rejects names, values and declarations before any engine run", () => {
	const cases = [
		{ values: { "1;cube(5)": 10 } },
		{ values: { liner_base_d: "1" } },
		{ values: { liner_base_d: "1;cube(5)" } },
		{ values: { liner_base_d: "1e2" } },
		{ values: { liner_base_d: NaN } },
		{ values: { liner_base_d: Infinity } },
		{ values: { liner_base_d: 1e999 } },
		{ values: { unknown_parameter: 10 } },
		{ values: { liner_base_d: 9 } },
		{ values: { liner_base_d: 201 } },
		{ values: { liner_base_d: 95.1 } },
	];
	for (const { values } of cases) {
		const result = buildRenderArguments(validBundle, values);
		assert.equal(result.ok, false, JSON.stringify(values));
		assert.equal(result.error.kind, "script");
	}
	const badDeclaration = {
		...validBundle,
		parameters: [{ ...validBundle.parameters[0], name: "1;cube(5)" }],
	};
	const result = buildRenderArguments(badDeclaration, {});
	assert.equal(result.ok, false);
});

test("isValidSTL accepts binary and ASCII STL and rejects empty or truncated data", () => {
	const binary = new Uint8Array(84 + 50);
	new DataView(binary.buffer).setUint32(80, 1, true);
	assert.equal(isValidSTL(binary), true);
	assert.equal(isValidSTL(binary.subarray(0, 100)), false);
	assert.equal(isValidSTL(new Uint8Array(3)), false);
	assert.equal(isValidSTL(new TextEncoder().encode("solid box\nfacet normal 0 0 1\nendsolid box")), true);
	assert.equal(isValidSTL(new TextEncoder().encode("solid box\nendsolid box")), false);
	assert.equal(isValidSTL(new Uint8Array()), false);
	assert.equal(isValidSTL(null), false);
});

test("classifyEngineFailure separates memory failures from script failures", () => {
	assert.equal(classifyEngineFailure(new RangeError("allocation failed")).kind, "memory");
	assert.equal(classifyEngineFailure(new Error("RuntimeError: Aborted(cannot enlarge memory)")).kind, "memory");
	assert.equal(classifyEngineFailure(new Error("syntax error near ;")).kind, "script");
});

test("invalid inputs never fetch or import the engine", async () => {
	const badInputs = [
		{ "1;cube(5)": 10 },
		{ liner_base_d: "1" },
		{ liner_base_d: "1;cube(5)" },
		{ liner_base_d: NaN },
		{ liner_base_d: 1e999 },
		{ unknown: 10 },
	];
	for (const values of badInputs) {
		const calls = [];
		const fetchImpl = async (url) => {
			calls.push(url);
			assert.equal(url.endsWith(".scad.json"), true, `engine fetched for ${JSON.stringify(values)}: ${url}`);
			return response();
		};
		const result = await handleRenderRequest(
			{ modelId: "smart_pot", assetBase: ASSET_BASE, values },
			{ fetch: fetchImpl, locationHref: LOCATION },
		);
		assert.equal(result.ok, false);
		assert.equal(result.error.kind, "script");
		assert.deepEqual(calls, ["http://localhost/models/assets/v1/smart_pot.scad.json"]);
	}
});

test("bundle download failures classify as download or outdated", async () => {
	const cases = [
		[response({ status: 404, ok: false }), "outdated"],
		[response({ status: 500, ok: false }), "download"],
		[response({ redirected: true }), "download"],
		[response({ contentType: "text/html" }), "download"],
		[response({ failJson: true }), "download"],
		[null, "download"],
	];
	for (const [bundleResponse, kind] of cases) {
		const fetchImpl = async (url) => {
			if (bundleResponse === null) {
				throw new TypeError(`network down: ${url}`);
			}
			return bundleResponse;
		};
		const result = await handleRenderRequest(
			{ modelId: "smart_pot", assetBase: ASSET_BASE, values: { liner_base_d: 95 } },
			{ fetch: fetchImpl, locationHref: LOCATION },
		);
		assert.equal(result.ok, false);
		assert.equal(result.error.kind, kind);
	}
});

test("engine asset download failures classify as download or outdated", async () => {
	const engineCases = [
		[response({ status: 404, ok: false }), "outdated"],
		[response({ status: 503, ok: false }), "download"],
		[response({ redirected: true }), "download"],
		[null, "download"],
	];
	for (const [engineResponse, kind] of engineCases) {
		const fetchImpl = async (url) => {
			if (url.endsWith(".scad.json")) {
				return response();
			}
			if (engineResponse === null) {
				throw new TypeError(`network down: ${url}`);
			}
			return engineResponse;
		};
		const result = await handleRenderRequest(
			{ modelId: "smart_pot", assetBase: ASSET_BASE, values: { liner_base_d: 95 } },
			{ fetch: fetchImpl, locationHref: LOCATION },
		);
		assert.equal(result.ok, false);
		assert.equal(result.error.kind, kind);
	}
});

let passed = 0;
for (const [name, fn] of tests) {
	await fn();
	passed += 1;
	console.log(`ok ${passed} - ${name}`);
}
console.log(`${passed} openscad_worker tests passed`);
