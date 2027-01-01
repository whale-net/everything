// Node tests for model_customize.js.
import assert from "node:assert/strict";
import { validateValue, customFileName, mountCustomizer } from "./model_customize.js";

const tests = [];
const test = (name, fn) => tests.push([name, fn]);

const boardL = {
	Name: "board_l",
	Label: "Perfboard length",
	Measure: "Along the long edge.",
	Unit: "mm",
	Default: 80,
	Min: 73.5,
	Max: 100,
	Step: 0.5,
	Mates: [],
};
const boardW = {
	Name: "board_w",
	Label: "Perfboard width",
	Measure: "Across the short edge.",
	Unit: "mm",
	Default: 20,
	Min: 16,
	Max: 30,
	Step: 0.5,
	Mates: ["Carrier body", "Carrier lid"],
};
const muxL = {
	Name: "mux_board_l",
	Label: "Mux board length",
	Unit: "mm",
	Default: 31.5,
	Min: 24,
	Max: 40,
	Step: 0.1,
	Mates: ["Mux lid"],
};
const muxW = {
	Name: "mux_board_w",
	Label: "Mux board width",
	Unit: "mm",
	Default: 21.4,
	Min: 20.5,
	Max: 30,
	Step: 0.1,
	Mates: ["Mux lid"],
};

// ---- fake DOM ----------------------------------------------------------------

function makeElement(tag, id = "") {
	const listeners = new Map();
	const element = {
		tagName: String(tag).toUpperCase(),
		id,
		attributes: new Map(),
		children: [],
		listeners,
		textContent: "",
		hidden: false,
		disabled: false,
		className: "",
		type: "",
		value: "",
		classList: {
			added: new Set(),
			add(name) {
				this.added.add(name);
			},
			remove(name) {
				this.added.delete(name);
			},
			contains(name) {
				return this.added.has(name);
			},
		},
		setAttribute(name, value) {
			const text = String(value);
			this.attributes.set(name, text);
			if (name === "id") {
				this.id = text;
			}
		},
		removeAttribute(name) {
			this.attributes.delete(name);
		},
		getAttribute(name) {
			return this.attributes.has(name) ? this.attributes.get(name) : null;
		},
		addEventListener(type, handler) {
			if (!listeners.has(type)) {
				listeners.set(type, []);
			}
			listeners.get(type).push(handler);
		},
		removeEventListener(type, handler) {
			const list = listeners.get(type) || [];
			const index = list.indexOf(handler);
			if (index >= 0) {
				list.splice(index, 1);
			}
		},
		dispatch(type, event = { preventDefault() {} }) {
			for (const handler of [...(listeners.get(type) || [])]) {
				handler(event);
			}
		},
		appendChild(child) {
			this.children.push(child);
			return child;
		},
		replaceChildren(...kids) {
			this.children = [...kids];
		},
	};
	return element;
}

function statusText(statusEl) {
	const parts = [];
	const walk = (node) => {
		if (!node) {
			return;
		}
		if (node.textContent) {
			parts.push(node.textContent);
		}
		for (const child of node.children || []) {
			walk(child);
		}
	};
	walk(statusEl);
	return parts.join(" ");
}

function findButton(statusEl, label) {
	for (const child of statusEl.children[0]?.children || []) {
		if (child.tagName === "BUTTON" && child.textContent === label) {
			return child;
		}
	}
	return null;
}

function makeDocument() {
	const elements = [];
	return {
		created: elements,
		createElement(tag) {
			const element = makeElement(tag);
			elements.push(element);
			return element;
		},
		getElementById() {
			return null;
		},
	};
}

function makeHarness(overrides = {}) {
	const parameters = overrides.parameters || [boardL, boardW];
	const modelId = overrides.modelId || "perfboard";
	const defaultStlUrl = overrides.defaultStlUrl || `/models/assets/v1/${modelId}.stl`;
	const defaultFileName = `leaflab-${modelId}.stl`;
	const controls = {};
	const errors = {};
	const resets = {};
	for (const parameter of parameters) {
		controls[parameter.Name] = makeElement("input", `param-${parameter.Name}`);
		controls[parameter.Name].value = String(parameter.Default);
		errors[parameter.Name] = makeElement("p", `param-${parameter.Name}-error`);
		resets[parameter.Name] = makeElement("button");
	}
	const download = makeElement("a", "model-download");
	download.setAttribute("href", defaultStlUrl);
	download.setAttribute("download", defaultFileName);
	const downloadReason = makeElement("p", "model-download-reason");
	downloadReason.hidden = true;
	const downloadMates = makeElement("p", "model-download-mates");
	downloadMates.hidden = true;
	const resetAll = makeElement("button", "model-parameters-reset-all");
	const statusEl = makeElement("div", "model-customize-status");
	const doc = makeDocument();
	const viewer = {
		loads: [],
		disposed: false,
		throwOnLoad: overrides.viewerThrows || false,
		load(source) {
			if (this.throwOnLoad) {
				throw new Error("viewer failed");
			}
			this.loads.push(source);
		},
		dispose() {
			this.disposed = true;
		},
	};
	const createdRenderers = [];
	const timers = [];
	const blobs = [];
	const revoked = [];
	const location = {
		reloads: 0,
		reload() {
			this.reloads += 1;
		},
	};
	let blobCount = 0;

	const deps = {
		modelId,
		assetBase: "/models/assets/v1/",
		defaultStlUrl,
		parameters,
		controls,
		errors,
		resets,
		download,
		downloadReason,
		downloadMates,
		resetAll,
		statusEl,
		document: doc,
		viewer,
		location,
		debounceMs: 250,
		setTimeout(fn, ms) {
			const entry = { fn, ms, cleared: false, ran: false };
			timers.push(entry);
			return entry;
		},
		clearTimeout(entry) {
			if (entry) {
				entry.cleared = true;
			}
		},
		createRenderer(options) {
			const renderer = {
				options,
				renders: [],
				cancels: 0,
				disposed: false,
				render(values) {
					this.renders.push({ ...values });
				},
				cancel() {
					this.cancels += 1;
				},
				dispose() {
					this.disposed = true;
				},
			};
			createdRenderers.push(renderer);
			return renderer;
		},
		Blob: class FakeBlob {
			constructor(parts, options) {
				this.parts = parts;
				this.type = options?.type;
			}
		},
		createObjectURL(blob) {
			blobCount += 1;
			const url = `blob:test/${blobCount}`;
			blobs.push({ url, blob });
			return url;
		},
		revokeObjectURL(url) {
			revoked.push(url);
		},
	};

	const customizer = mountCustomizer(deps);
	const harness = {
		parameters,
		controls,
		errors,
		resets,
		download,
		downloadReason,
		downloadMates,
		resetAll,
		statusEl,
		viewer,
		document: doc,
		timers,
		blobs,
		revoked,
		location,
		createdRenderers,
		defaultStlUrl,
		defaultFileName,
		customizer,
		async settle() {
			await new Promise((resolve) => setImmediate(resolve));
			await new Promise((resolve) => setImmediate(resolve));
		},
		flushTimers() {
			for (const timer of timers) {
				if (!timer.cleared && !timer.ran) {
					timer.ran = true;
					timer.fn();
				}
			}
		},
		edit(name, value) {
			controls[name].value = String(value);
			controls[name].dispatch("input");
		},
		renderer() {
			return createdRenderers.at(-1);
		},
		async editAndStart(name, value) {
			this.edit(name, value);
			this.flushTimers();
			await this.settle();
			return this.renderer();
		},
		emit(values, update) {
			const renderer = this.renderer();
			assert.ok(renderer, "renderer must exist before emitting state");
			renderer.options.onState({ values, ...update });
		},
		async ready(values, stl) {
			this.emit(values, { state: "working" });
			this.emit(values, { state: "ready", stl });
		},
		dispose() {
			customizer.dispose();
		},
	};
	return harness;
}

function assertDownloadUnavailable(harness, reasonPattern) {
	assert.equal(harness.download.getAttribute("href"), null, "download must have no href");
	assert.equal(harness.download.getAttribute("download"), null);
	assert.equal(harness.download.getAttribute("aria-disabled"), "true");
	assert.equal(harness.downloadReason.hidden, false);
	assert.ok(harness.downloadReason.textContent, "reason text must be present");
	if (reasonPattern) {
		assert.match(harness.downloadReason.textContent, reasonPattern);
	}
}

function assertDownloadAvailable(harness, href, filename) {
	assert.equal(harness.download.getAttribute("href"), href);
	assert.equal(harness.download.getAttribute("download"), filename);
	assert.equal(harness.download.getAttribute("aria-disabled"), null);
	assert.equal(harness.downloadReason.hidden, true);
}

// ---- validation table --------------------------------------------------------

test("validation rejects invalid text without starting a render", () => {
	const valid = [
		["80", 80],
		["73.5", 73.5],
		["100", 100],
		["80.5", 80.5],
		["80.0", 80],
	];
	for (const [raw, value] of valid) {
		const result = validateValue(raw, boardL);
		assert.equal(result.ok, true, `${raw} should be valid`);
		assert.equal(result.value, value);
	}
	const invalid = [
		"",
		"   ",
		"abc",
		"1;cube(5)",
		"1e999",
		"12,5",
		"NaN",
		"Infinity",
		"73.4",
		"100.1",
		"80.25",
		"73",
		"101",
		null,
		undefined,
	];
	for (const raw of invalid) {
		const result = validateValue(raw, boardL);
		assert.equal(result.ok, false, `${String(raw)} should be invalid`);
		assert.equal(typeof result.error, "string");
		assert.match(result.error, /73\.5/, "error must name the minimum");
		assert.match(result.error, /100/, "error must name the maximum");
		assert.match(result.error, /mm/, "error must include the unit");
	}
	const stepError = validateValue("80.25", boardL);
	assert.match(stepError.error, /steps of 0\.5/);
});

// ---- file names --------------------------------------------------------------

test("file names keep the default name at defaults and append non-defaults in declared order", () => {
	assert.equal(
		customFileName("mux_box", [muxL, muxW], { mux_board_l: 31.5, mux_board_w: 21.4 }),
		"leaflab-mux_box.stl",
	);
	assert.equal(
		customFileName("mux_box", [muxL, muxW], { mux_board_l: "31.5", mux_board_w: "21.4" }),
		"leaflab-mux_box.stl",
	);
	assert.equal(
		customFileName("mux_box", [muxL, muxW], { mux_board_w: 25, mux_board_l: 32 }),
		"leaflab-mux_box_mux_board_l-32_mux_board_w-25.stl",
	);
	assert.equal(
		customFileName("mux_box", [muxL, muxW], { mux_board_l: 31.5, mux_board_w: 25.1 }),
		"leaflab-mux_box_mux_board_w-25.1.stl",
	);
	assert.equal(
		customFileName("perfboard", [boardL, boardW], { board_l: 85.5, board_w: 20 }),
		"leaflab-perfboard_board_l-85.5.stl",
	);
});

// ---- mounted customizer ------------------------------------------------------

test("opening the page shows defaults, no renderer and a working download", () => {
	const h = makeHarness();
	assert.equal(h.createdRenderers.length, 0, "no renderer on open");
	for (const parameter of h.parameters) {
		assert.equal(h.controls[parameter.Name].value, String(parameter.Default));
		assert.equal(h.controls[parameter.Name].disabled, false);
		assert.equal(h.errors[parameter.Name].hidden, true);
	}
	assertDownloadAvailable(h, h.defaultStlUrl, "leaflab-perfboard.stl");
	assert.equal(h.downloadMates.hidden, true);
	assert.equal(statusText(h.statusEl), "");
	assert.equal(h.timers.length, 0);
	assert.equal(h.viewer.loads.length, 0);
	h.dispose();
});

test("a valid change debounces, renders, and updates preview and download on ready", async () => {
	const h = makeHarness();
	h.edit("board_l", "85");
	assert.equal(h.createdRenderers.length, 0, "render is debounced");
	assert.equal(h.timers.length, 1);
	assertDownloadUnavailable(h, /Rendering/);
	assert.match(statusText(h.statusEl), /Rendering/);

	h.flushTimers();
	await h.settle();
	assert.equal(h.createdRenderers.length, 1, "one renderer created on first valid edit");
	const renderer = h.renderer();
	assert.deepEqual(renderer.renders, [{ board_l: 85, board_w: 20 }]);
	assertDownloadUnavailable(h, /Rendering/);

	h.emit({ board_l: 85, board_w: 20 }, { state: "working" });
	assert.match(statusText(h.statusEl), /Rendering/);
	assert.ok(findButton(h.statusEl, "Cancel"), "working state offers Cancel");
	assertDownloadUnavailable(h, /Rendering/);

	const stl1 = new Uint8Array([1, 2, 3, 4]);
	h.emit({ board_l: 85, board_w: 20 }, { state: "ready", stl: stl1 });
	assertDownloadAvailable(h, h.blobs[0].url, "leaflab-perfboard_board_l-85.stl");
	assert.equal(h.blobs[0].blob.parts[0], stl1);
	assert.equal(h.viewer.loads.at(-1), stl1, "viewer gets the same full-detail bytes");
	assert.match(statusText(h.statusEl), /Ready/);
	assert.equal(h.downloadMates.hidden, true, "board_l has no mates to remind about");

	const stl2 = new Uint8Array([9, 8, 7]);
	h.edit("board_w", "25");
	h.flushTimers();
	await h.settle();
	assert.deepEqual(renderer.renders.at(-1), { board_l: 85, board_w: 25 });
	assert.equal(h.createdRenderers.length, 1, "renderer is reused");
	h.emit({ board_l: 85, board_w: 25 }, { state: "ready", stl: stl2 });
	assertDownloadAvailable(h, h.blobs[1].url, "leaflab-perfboard_board_l-85_board_w-25.stl");
	assert.equal(h.viewer.loads.at(-1), stl2);
	assert.deepEqual(h.revoked, [h.blobs[0].url], "old blob URL is revoked");
	assert.equal(h.downloadMates.textContent, "Use the same value on: Carrier body, Carrier lid");
	assert.equal(h.downloadMates.hidden, false, "non-default parameter with mates shows reminder");
	h.dispose();
});

test("invalid inputs show an inline error on that control and never render", async () => {
	for (const raw of ["", "abc", "1;cube(5)", "1e999", "12,5", "73.4", "100.1", "80.25"]) {
		const h = makeHarness();
		h.edit("board_l", raw);
		const error = h.errors.board_l;
		assert.equal(error.hidden, false, `${JSON.stringify(raw)} error must show`);
		assert.match(error.textContent, /73\.5/);
		assert.equal(h.controls.board_l.value, raw, "raw text stays visible for correction");
		assert.equal(h.controls.board_l.getAttribute("aria-invalid"), "true");
		assert.equal(
			h.controls.board_l.getAttribute("aria-describedby"),
			"param-board_l-error",
		);
		assert.equal(h.controls.board_w.getAttribute("aria-invalid"), null);
		assert.equal(h.timers.length, 0, "invalid input starts no debounce timer");
		assert.equal(h.createdRenderers.length, 0, "invalid input starts no render");
		assertDownloadUnavailable(h, /invalid/i);
		assert.match(statusText(h.statusEl), /Fix the highlighted values/);
		h.dispose();
	}
});

test("an invalid value while rendering cancels the render and disables download", async () => {
	const h = makeHarness();
	const renderer = await h.editAndStart("board_l", "85");
	h.emit({ board_l: 85, board_w: 20 }, { state: "working" });
	h.edit("board_l", "1;cube(5)");
	assert.equal(renderer.cancels, 1, "running render is cancelled");
	assertDownloadUnavailable(h, /invalid/i);
	assert.equal(h.errors.board_l.hidden, false);
	assert.equal(h.timers.filter((t) => !t.ran && !t.cleared).length, 0);
	assert.equal(renderer.renders.length, 1);
	h.dispose();
});

test("returning to defaults restores the packaged STL without rendering", async () => {
	const h = makeHarness();
	h.edit("board_l", "85");
	h.edit("board_l", "80");
	await h.settle();
	assert.equal(h.createdRenderers.length, 0, "no render for a round trip to defaults");
	assertDownloadAvailable(h, h.defaultStlUrl, "leaflab-perfboard.stl");
	assert.equal(h.timers.every((t) => t.cleared || !t.ran), true);

	const started = makeHarness();
	await started.editAndStart("board_l", "85");
	const stl = new Uint8Array([1, 2, 3]);
	await started.ready({ board_l: 85, board_w: 20 }, stl);
	assert.equal(started.viewer.loads.at(-1), stl);
	const rendersBefore = started.renderer().renders.length;
	started.edit("board_l", "80");
	assert.equal(started.renderer().renders.length, rendersBefore, "no render after reset");
	assertDownloadAvailable(started, started.defaultStlUrl, "leaflab-perfboard.stl");
	assert.equal(started.viewer.loads.at(-1), started.defaultStlUrl, "preview restored");
	assert.deepEqual(started.revoked, [started.blobs[0].url]);
	started.dispose();
});

test("failure messages distinguish engine download, memory and script errors and retry works", async () => {
	const cases = [
		["download", /engine could not be downloaded/i],
		["memory", /out of memory/i],
		["script", /script could not be rendered/i],
	];
	const messages = new Set();
	for (const [kind, pattern] of cases) {
		const h = makeHarness();
		const renderer = await h.editAndStart("board_l", "85");
		h.emit({ board_l: 85, board_w: 20 }, { state: "working" });
		h.emit(
			{ board_l: 85, board_w: 20 },
			{ state: "failed", error: { kind, message: "internal detail" } },
		);
		const text = statusText(h.statusEl);
		assert.match(text, pattern, `${kind} message`);
		messages.add(text);
		assertDownloadUnavailable(h, /until a render succeeds/i);
		assert.ok(findButton(h.statusEl, "Retry"), "failed state offers Retry");
		assert.ok(findButton(h.statusEl, "Reset"), "failed state offers Reset");
		assert.equal(findButton(h.statusEl, "Reload"), null, "unexpected Reload button");

		const before = renderer.renders.length;
		findButton(h.statusEl, "Retry").dispatch("click");
		await h.settle();
		assert.equal(renderer.renders.length, before + 1, "Retry renders again");
		assert.equal(h.location.reloads, 0, "Retry must not reload the page");
		assert.match(statusText(h.statusEl), /Rendering/);
		h.emit({ board_l: 85, board_w: 20 }, { state: "ready", stl: new Uint8Array([1]) });
		assertDownloadAvailable(
			h,
			h.blobs[0].url,
			"leaflab-perfboard_board_l-85.stl",
		);
		h.dispose();
	}
	assert.equal(messages.size, 3, "each failure kind has its own plain-language message");

	const outdated = makeHarness();
	await outdated.editAndStart("board_l", "85");
	outdated.emit(
		{ board_l: 85, board_w: 20 },
		{ state: "failed", error: { kind: "outdated", message: "x" } },
	);
	assert.match(statusText(outdated.statusEl), /LeafLab was updated/);
	const reload = findButton(outdated.statusEl, "Reload");
	assert.ok(reload, "outdated assets offer Reload");
	reload.dispatch("click");
	assert.equal(outdated.location.reloads, 1);
	outdated.dispose();
});

test("cancel keeps values, disables download and offers Render to try again", async () => {
	const h = makeHarness();
	const renderer = await h.editAndStart("board_l", "85");
	h.emit({ board_l: 85, board_w: 20 }, { state: "working" });
	findButton(h.statusEl, "Cancel").dispatch("click");
	assert.equal(renderer.cancels, 1);
	assert.equal(h.controls.board_l.value, "85", "entered values stay visible");
	assertDownloadUnavailable(h, /cancelled/i);
	assert.match(statusText(h.statusEl), /cancelled/i);
	const retry = findButton(h.statusEl, "Render");
	assert.ok(retry, "cancelled state offers Render");
	retry.dispatch("click");
	await h.settle();
	assert.equal(renderer.renders.length, 2);
	assertDownloadUnavailable(h, /Rendering/);
	h.emit({ board_l: 85, board_w: 20 }, { state: "ready", stl: new Uint8Array([1]) });
	assertDownloadAvailable(h, h.blobs[0].url, "leaflab-perfboard_board_l-85.stl");
	h.dispose();
});

test("a failed viewer still allows the customized STL download", async () => {
	const h = makeHarness({ viewerThrows: true });
	await h.editAndStart("board_l", "85");
	const stl = new Uint8Array([4, 5, 6]);
	h.emit({ board_l: 85, board_w: 20 }, { state: "ready", stl });
	assertDownloadAvailable(h, h.blobs[0].url, "leaflab-perfboard_board_l-85.stl");
	assert.equal(h.blobs[0].blob.parts[0], stl);
	h.dispose();
});

test("reset all returns controls and download to defaults and disposes renderer and viewer", async () => {
	const h = makeHarness();
	const renderer = await h.editAndStart("board_l", "85");
	h.emit({ board_l: 85, board_w: 20 }, { state: "working" });
	h.resetAll.dispatch("click");
	assert.equal(renderer.cancels, 1);
	assert.equal(h.controls.board_l.value, "80");
	assertDownloadAvailable(h, h.defaultStlUrl, "leaflab-perfboard.stl");
	assert.match(statusText(h.statusEl), /default model/);

	await h.editAndStart("board_l", "90");
	h.emit({ board_l: 90, board_w: 20 }, { state: "ready", stl: new Uint8Array([7]) });
	h.dispose();
	assert.equal(renderer.disposed, true, "renderer disposed");
	assert.equal(h.viewer.disposed, true, "viewer disposed");
	assert.deepEqual(h.revoked, [h.blobs[0].url]);
	assert.equal(h.controls.board_l.disabled, true);
	assert.equal(h.resetAll.disabled, true);
});

let failed = 0;
for (const [name, fn] of tests) {
	try {
		await fn();
	} catch (error) {
		failed += 1;
		console.error(`FAIL ${name}: ${error?.stack ?? error}`);
	}
}
if (failed > 0) {
	process.exit(1);
}
console.log(`model_customize: ${tests.length} passed`);
