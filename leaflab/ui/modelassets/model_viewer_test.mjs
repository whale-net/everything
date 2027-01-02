// Node tests for model_viewer.js with an injectable fake renderer and fake DOM.
// Packaged STLs and the rewritten three.js modules are copied beside this file
// by model_viewer_node_test.sh.
import assert from "node:assert/strict";
import fs from "node:fs";
import { mountViewer } from "./model_viewer.js";

const tests = [];
const test = (name, fn) => tests.push([name, fn]);

const packagedSTL = (id) => fs.readFileSync(new URL(`./leaflab-${id}.stl`, import.meta.url));

function makeElement(tag = "div") {
	const listeners = new Map();
	const el = {
		tagName: tag.toUpperCase(),
		hidden: false,
		textContent: "",
		className: "",
		style: {},
		children: [],
		attrs: {},
		parentNode: null,
		setAttribute(name, value) {
			this.attrs[name] = String(value);
		},
		getAttribute(name) {
			return Object.prototype.hasOwnProperty.call(this.attrs, name)
				? this.attrs[name]
				: null;
		},
		appendChild(child) {
			if (child.parentNode && typeof child.parentNode.removeChild === "function") {
				child.parentNode.removeChild(child);
			}
			child.parentNode = this;
			this.children.push(child);
			return child;
		},
		removeChild(child) {
			const i = this.children.indexOf(child);
			if (i >= 0) {
				this.children.splice(i, 1);
				child.parentNode = null;
			}
		},
		remove() {
			if (this.parentNode && typeof this.parentNode.removeChild === "function") {
				this.parentNode.removeChild(this);
			}
		},
		addEventListener(type, fn) {
			if (!listeners.has(type)) {
				listeners.set(type, []);
			}
			listeners.get(type).push(fn);
		},
		removeEventListener(type, fn) {
			const arr = listeners.get(type);
			if (!arr) {
				return;
			}
			const i = arr.indexOf(fn);
			if (i >= 0) {
				arr.splice(i, 1);
			}
		},
		dispatch(type, event = {}) {
			const ev = { preventDefault() {}, ...event };
			for (const fn of [...(listeners.get(type) || [])]) {
				fn(ev);
			}
			return ev;
		},
		listenerCount(type) {
			if (type) {
				return (listeners.get(type) || []).length;
			}
			let count = 0;
			for (const arr of listeners.values()) {
				count += arr.length;
			}
			return count;
		},
	};
	return el;
}

function makeUi() {
	const ids = {};
	for (const id of [
		"model-viewer-status",
		"model-viewer-canvas",
		"model-viewer-size",
		"model-viewer-reset",
		"model-viewer-reset-wrap",
		"model-viewer-error",
		"model-viewer-error-wrap",
	]) {
		ids[id] = makeElement("div");
	}
	const canvasHost = ids["model-viewer-canvas"];
	canvasHost.clientWidth = 640;
	canvasHost.clientHeight = 360;
	const root = makeElement("div");
	root.hidden = true;
	root.querySelector = (selector) => {
		if (selector.startsWith("#")) {
			return ids[selector.slice(1)] || null;
		}
		return null;
	};
	const fallback = makeElement("div");
	fallback.hidden = false;
	root.parentNode = {
		querySelector(selector) {
			return selector === "#model-viewer-fallback" ? fallback : null;
		},
	};
	const download = makeElement("a");
	download.setAttribute("href", "/models/assets/v1/mux_box.stl");
	download.setAttribute("download", "leaflab-mux_box.stl");
	download.textContent = "Download STL";
	const reloads = [];
	const doc = {
		createElement(tag) {
			return makeElement(tag);
		},
		getElementById(id) {
			return ids[id] || null;
		},
		documentElement: null,
	};
	const win = {
		matchMedia: () => ({ matches: true }),
		addEventListener() {},
		removeEventListener() {},
		location: {
			reload() {
				reloads.push(1);
			},
		},
		devicePixelRatio: 1,
	};
	return { root, ids, fallback, download, doc, win, reloads };
}

function snapshotDownload(download) {
	return {
		hidden: download.hidden,
		attrs: { ...download.attrs },
		listeners: download.listenerCount(),
		text: download.textContent,
	};
}

function textOf(el) {
	if (!el) {
		return "";
	}
	const own = el.textContent || "";
	if (!el.children || el.children.length === 0) {
		return own;
	}
	return [own, ...el.children.map(textOf)].filter(Boolean).join(" ");
}

const errorText = (ui) => textOf(ui.ids["model-viewer-error"]);

function makeFakeRenderer(log) {
	return {
		setGeometry(geometry) {
			log.push({ type: "setGeometry", geometry });
		},
		clearGeometry() {
			log.push({ type: "clearGeometry" });
		},
		resetView() {
			log.push({ type: "resetView" });
		},
		resize() {
			log.push({ type: "resize" });
		},
		dispose() {
			log.push({ type: "dispose" });
		},
	};
}

function fakeGeometry({ x = 10, y = 20, z = 30 } = {}) {
	const box = {
		min: { x: 0, y: 0, z: 0 },
		max: { x, y, z },
		getCenter(v) {
			v.x = x / 2;
			v.y = y / 2;
			v.z = z / 2;
			return v;
		},
		getSize(v) {
			v.x = x;
			v.y = y;
			v.z = z;
			return v;
		},
	};
	return {
		attributes: { normal: {} },
		boundingBox: box,
		boundingSphere: { radius: Math.hypot(x, y, z) / 2 },
		disposed: false,
		computeBoundingBox() {
			this.boundingBox = box;
		},
		computeBoundingSphere() {
			this.boundingSphere = { radius: Math.hypot(x, y, z) / 2 };
		},
		computeVertexNormals() {},
		dispose() {
			this.disposed = true;
		},
	};
}

function fakeResponse(body, { status = 200, ok, headers = {}, redirected = false, url = "" } = {}) {
	const bytes = typeof body === "string" ? new TextEncoder().encode(body) : body;
	return {
		status,
		ok: ok ?? (status >= 200 && status < 300),
		redirected,
		url,
		headers: {
			get(name) {
				const key = Object.keys(headers).find(
					(k) => k.toLowerCase() === String(name).toLowerCase(),
				);
				return key !== undefined ? headers[key] : null;
			},
		},
		async arrayBuffer() {
			return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
		},
	};
}

function deferred() {
	let resolve;
	let reject;
	const promise = new Promise((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

function makeFakeModules({ webglThrows = false } = {}) {
	const state = { renderer: null, controls: null, camera: null, material: null };
	class Color {
		constructor(value) {
			this.value = value;
		}
		setRGB(r, g, b) {
			this.rgb = [r, g, b];
			return this;
		}
		copy(other) {
			this.value = other?.value ?? other;
			return this;
		}
	}
	class Vector3 {
		constructor(x = 0, y = 0, z = 0) {
			this.x = x;
			this.y = y;
			this.z = z;
		}
		set(x, y, z) {
			this.x = x;
			this.y = y;
			this.z = z;
			return this;
		}
		copy(v) {
			this.x = v.x;
			this.y = v.y;
			this.z = v.z;
			return this;
		}
		clone() {
			return new Vector3(this.x, this.y, this.z);
		}
		add(v) {
			this.x += v.x;
			this.y += v.y;
			this.z += v.z;
			return this;
		}
		multiplyScalar(s) {
			this.x *= s;
			this.y *= s;
			this.z *= s;
			return this;
		}
		normalize() {
			const length = Math.hypot(this.x, this.y, this.z) || 1;
			this.x /= length;
			this.y /= length;
			this.z /= length;
			return this;
		}
		length() {
			return Math.hypot(this.x, this.y, this.z);
		}
	}
	class Box3 {
		constructor() {
			this.min = new Vector3();
			this.max = new Vector3();
		}
		setFromBufferAttribute() {
			return this;
		}
	}
	class Scene {
		constructor() {
			this.children = [];
			this.background = null;
		}
		add(object) {
			this.children.push(object);
		}
		remove(object) {
			const i = this.children.indexOf(object);
			if (i >= 0) {
				this.children.splice(i, 1);
			}
		}
	}
	class PerspectiveCamera {
		constructor(fov, aspect, near, far) {
			this.fov = fov;
			this.aspect = aspect;
			this.near = near;
			this.far = far;
			this.up = new Vector3(0, 1, 0);
			this.position = new Vector3();
			state.camera = this;
		}
		add() {}
		updateProjectionMatrix() {}
	}
	class Light {
		constructor() {
			this.color = new Color();
			this.groundColor = new Color();
			this.position = new Vector3();
			this.target = {
				position: new Vector3(),
				updateMatrixWorld() {},
			};
			this.disposed = false;
		}
		dispose() {
			this.disposed = true;
		}
	}
	class HemisphereLight extends Light {}
	class DirectionalLight extends Light {}
	class MeshStandardMaterial {
		constructor() {
			this.color = new Color();
			this.disposed = false;
			state.material = this;
		}
		dispose() {
			this.disposed = true;
		}
	}
	class Mesh {
		constructor(geometry, material) {
			this.geometry = geometry;
			this.material = material;
		}
	}
	class Group {
		constructor() {
			this.children = [];
		}
		add(object) {
			this.children.push(object);
		}
	}
	class LineSegments extends Mesh {}
	class LineBasicMaterial extends MeshStandardMaterial {}
	class EdgesGeometry {
		dispose() {}
	}
	class GridHelper {
		constructor() {
			this.rotation = new Vector3();
			this.position = new Vector3();
			this.material = {};
		}
		dispose() {}
	}
	class WebGLRenderer {
		constructor(options) {
			if (webglThrows) {
				throw new Error("WebGL unavailable");
			}
			this.options = options;
			this.renders = 0;
			this.disposed = false;
			state.renderer = this;
		}
		render() {
			this.renders += 1;
		}
		setPixelRatio() {}
		setSize() {}
		dispose() {
			this.disposed = true;
		}
	}
	class OrbitControls {
		constructor(camera, dom) {
			this.camera = camera;
			this.dom = dom;
			this.target = new Vector3();
			this.updates = 0;
			this.disposed = false;
			this.listeners = new Map();
			state.controls = this;
		}
		update() {
			this.updates += 1;
		}
		addEventListener(type, fn) {
			if (!this.listeners.has(type)) {
				this.listeners.set(type, []);
			}
			this.listeners.get(type).push(fn);
		}
		removeEventListener(type, fn) {
			const arr = this.listeners.get(type);
			if (!arr) {
				return;
			}
			const i = arr.indexOf(fn);
			if (i >= 0) {
				arr.splice(i, 1);
			}
		}
		dispose() {
			this.disposed = true;
		}
	}
	const THREE = {
		Color,
		Vector3,
		Box3,
		Scene,
		PerspectiveCamera,
		HemisphereLight,
		DirectionalLight,
		MeshStandardMaterial,
		Mesh,
		Group,
		LineSegments,
		LineBasicMaterial,
		EdgesGeometry,
		GridHelper,
		WebGLRenderer,
		DoubleSide: 2,
		SRGBColorSpace: "srgb",
	};
	class STLLoader {
		parse() {
			return fakeGeometry();
		}
	}
	const importer = async (specifier) => {
		if (specifier.includes("three.module")) {
			return THREE;
		}
		if (specifier.includes("STLLoader")) {
			return { STLLoader };
		}
		if (specifier.includes("OrbitControls")) {
			return { OrbitControls };
		}
		throw new Error("unexpected import: " + specifier);
	};
	return { THREE, state, importer };
}

test("mountViewer exposes load, resetView and dispose", () => {
	const ui = makeUi();
	const viewer = mountViewer(ui.root, { document: ui.doc });
	assert.equal(typeof viewer.load, "function", "load missing");
	assert.equal(typeof viewer.resetView, "function", "resetView missing");
	assert.equal(typeof viewer.dispose, "function", "dispose missing");
	viewer.dispose();
});

test("shows measured size for packaged STLs", async () => {
	for (const [id, expected] of [
		["smart_pot", "Size: 162.2 × 139.8 × 100.0 mm"],
		["port_blank", "Size: 19.5 × 14.0 × 4.2 mm"],
	]) {
		const ui = makeUi();
		const log = [];
		const viewer = mountViewer(ui.root, {
			document: ui.doc,
			window: ui.win,
			renderer: makeFakeRenderer(log),
		});
		await viewer.load(packagedSTL(id));
		assert.equal(ui.ids["model-viewer-size"].textContent, expected, `${id} size text`);
		assert.equal(ui.ids["model-viewer-size"].hidden, false, `${id} size visible`);
		assert.equal(ui.ids["model-viewer-status"].hidden, true, `${id} status hidden`);
		assert.equal(ui.ids["model-viewer-reset"].hidden, false, `${id} reset visible`);
		assert.equal(ui.ids["model-viewer-error"].hidden, true, `${id} error hidden`);
		assert.equal(ui.fallback.hidden, true, `${id} fallback hidden`);
		assert.equal(ui.root.hidden, false, `${id} viewer visible`);
		assert.equal(log.filter((entry) => entry.type === "setGeometry").length, 1, `${id} geometry set`);
		viewer.dispose();
		assert.equal(log.filter((entry) => entry.type === "dispose").length, 1, `${id} renderer disposed`);
	}
});

test("switching models aborts the previous fetch and drops out-of-order responses", async () => {
	const ui = makeUi();
	const log = [];
	const first = deferred();
	const second = deferred();
	const calls = [];
	const geometries = {
		a: fakeGeometry({ x: 9, y: 8, z: 7 }),
		b: fakeGeometry({ x: 1, y: 2, z: 3 }),
	};
	const fetch = (url, options) => {
		const pending = calls.length === 0 ? first : second;
		calls.push({ url, signal: options.signal });
		return pending.promise;
	};
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		fetch,
		renderer: makeFakeRenderer(log),
		parseSTL: async (buffer) => geometries[new TextDecoder().decode(new Uint8Array(buffer))],
	});

	const loadA = viewer.load("/models/assets/v1/a.stl");
	assert.equal(calls.length, 1, "first fetch started");
	assert.equal(calls[0].signal.aborted, false);
	assert.equal(ui.ids["model-viewer-status"].hidden, false, "loading status visible");
	assert.equal(ui.ids["model-viewer-status"].textContent, "Loading 3D preview…");
	assert.equal(ui.fallback.hidden, true, "fallback hidden while loading");

	const loadB = viewer.load("/models/assets/v1/b.stl");
	assert.equal(calls.length, 2, "second fetch started");
	assert.equal(calls[0].signal.aborted, true, "switching aborts previous fetch");
	assert.equal(calls[1].signal.aborted, false);

	second.resolve(fakeResponse("b"));
	await loadB;
	assert.equal(ui.ids["model-viewer-size"].textContent, "Size: 1.0 × 2.0 × 3.0 mm");

	first.resolve(fakeResponse("a"));
	await loadA;
	assert.equal(
		ui.ids["model-viewer-size"].textContent,
		"Size: 1.0 × 2.0 × 3.0 mm",
		"late first response must not replace the second model",
	);
	const setGeometry = log.filter((entry) => entry.type === "setGeometry");
	assert.equal(setGeometry.length, 1, "only latest load renders");
	assert.equal(setGeometry[0].geometry, geometries.b);
	assert.equal(ui.ids["model-viewer-error"].hidden, true);
	viewer.dispose();
});

test("late parse from a superseded load is dropped", async () => {
	const ui = makeUi();
	const log = [];
	const parseA = deferred();
	const parseB = deferred();
	const geometryB = fakeGeometry({ x: 2, y: 3, z: 4 });
	const parseSTL = (buffer) => {
		const tag = new Uint8Array(buffer)[0];
		return tag === 1 ? parseA.promise : parseB.promise;
	};
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		renderer: makeFakeRenderer(log),
		parseSTL,
	});
	const loadA = viewer.load(new Uint8Array([1]));
	const loadB = viewer.load(new Uint8Array([2]));
	parseB.resolve(geometryB);
	await loadB;
	assert.equal(ui.ids["model-viewer-size"].textContent, "Size: 2.0 × 3.0 × 4.0 mm");

	parseA.resolve(fakeGeometry({ x: 9, y: 9, z: 9 }));
	await loadA;
	assert.equal(
		ui.ids["model-viewer-size"].textContent,
		"Size: 2.0 × 3.0 × 4.0 mm",
		"late parse must not replace the latest model",
	);
	const setGeometry = log.filter((entry) => entry.type === "setGeometry");
	assert.equal(setGeometry.length, 1);
	assert.equal(setGeometry[0].geometry, geometryB);
	viewer.dispose();
});

test("each failure class shows its message and leaves the download untouched", async () => {
	const url = "/models/assets/v1/mux_box.stl";
	const cases = [
		{
			name: "network fetch failure",
			load: url,
			deps: {
				fetch: async () => {
					throw new TypeError("offline");
				},
			},
			expected: /could not be downloaded/,
		},
		{
			name: "unexpected HTTP status",
			load: url,
			deps: {
				fetch: async () =>
					fakeResponse(new Uint8Array(), { status: 500, ok: false, headers: { "Content-Type": "model/stl" } }),
			},
			expected: /could not be downloaded/,
		},
		{
			name: "non-STL response",
			load: url,
			deps: {
				fetch: async () =>
					fakeResponse(new Uint8Array([1]), { headers: { "Content-Type": "text/plain" } }),
			},
			expected: /unexpected response/,
		},
		{
			name: "sign-in required",
			load: url,
			deps: {
				fetch: async () =>
					fakeResponse(new Uint8Array(), { status: 401, ok: false, headers: { "Content-Type": "text/html" } }),
			},
			expected: /sign-in has expired/,
		},
		{
			name: "sign-in redirect",
			load: url,
			deps: {
				fetch: async () =>
					fakeResponse(new Uint8Array([1]), {
						redirected: true,
						url: "/auth/login",
						headers: { "Content-Type": "model/stl" },
					}),
			},
			expected: /sign-in has expired/,
		},
		{
			name: "STL parse failure",
			load: new Uint8Array([1]),
			deps: {
				parseSTL: async () => {
					throw new Error("bad stl");
				},
			},
			expected: /could not read this model/,
		},
	];
	for (const item of cases) {
		const ui = makeUi();
		const before = snapshotDownload(ui.download);
		const log = [];
		const viewer = mountViewer(ui.root, {
			document: ui.doc,
			window: ui.win,
			renderer: makeFakeRenderer(log),
			...item.deps,
		});
		await viewer.load(item.load);
		assert.equal(ui.ids["model-viewer-error"].hidden, false, `${item.name}: error visible`);
		assert.equal(ui.ids["model-viewer-error-wrap"].hidden, false, `${item.name}: error wrap visible`);
		assert.equal(ui.ids["model-viewer-canvas"].hidden, true, `${item.name}: canvas hidden`);
		assert.match(errorText(ui), item.expected, `${item.name}: message`);
		assert.deepEqual(snapshotDownload(ui.download), before, `${item.name}: download untouched`);
		assert.equal(log.filter((entry) => entry.type === "setGeometry").length, 0, `${item.name}: no geometry`);
		viewer.dispose();
	}
});

test("outdated asset 404 offers a Reload button that reloads the page", async () => {
	const ui = makeUi();
	const before = snapshotDownload(ui.download);
	const reloads = [];
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		location: {
			reload() {
				reloads.push(1);
			},
		},
		fetch: async () =>
			fakeResponse(new Uint8Array(), { status: 404, ok: false, headers: { "Content-Type": "text/plain" } }),
		renderer: makeFakeRenderer([]),
	});
	await viewer.load("/models/assets/outdated/mux_box.stl");
	assert.match(errorText(ui), /LeafLab was updated/);
	const button = ui.ids["model-viewer-error"].children.find((child) => child.tagName === "BUTTON");
	assert.ok(button, "reload button missing");
	assert.equal(button.textContent, "Reload");
	assert.equal(reloads.length, 0, "must not reload before the user asks");
	button.dispatch("click");
	assert.equal(reloads.length, 1, "Reload button reloads the page");
	assert.deepEqual(snapshotDownload(ui.download), before, "download untouched");
	viewer.dispose();
});

test("module load failure reports the plain-language fallback message", async () => {
	const ui = makeUi();
	const before = snapshotDownload(ui.download);
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		importModule: async () => {
			throw new Error("module blocked");
		},
	});
	await viewer.load(new Uint8Array([1]));
	assert.match(errorText(ui), /interactive 3D preview could not load/);
	assert.equal(ui.ids["model-viewer-error"].hidden, false);
	assert.deepEqual(snapshotDownload(ui.download), before, "download untouched");
	viewer.dispose();
});

test("WebGL unavailable reports the browser message", async () => {
	const ui = makeUi();
	const before = snapshotDownload(ui.download);
	const fake = makeFakeModules({ webglThrows: true });
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		importModule: fake.importer,
		parseSTL: async () => fakeGeometry(),
	});
	await viewer.load(new Uint8Array([1]));
	assert.match(errorText(ui), /not available in this browser/);
	assert.equal(ui.ids["model-viewer-canvas"].hidden, true);
	assert.deepEqual(snapshotDownload(ui.download), before, "download untouched");
	viewer.dispose();
});

test("lost WebGL context reports the stopped message and clears geometry", async () => {
	const ui = makeUi();
	const before = snapshotDownload(ui.download);
	const fake = makeFakeModules();
	const geometry = fakeGeometry();
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		importModule: fake.importer,
		parseSTL: async () => geometry,
	});
	await viewer.load(new Uint8Array([1]));
	const canvas = ui.ids["model-viewer-canvas"].children[0];
	assert.ok(canvas, "default renderer must append a canvas");
	canvas.dispatch("webglcontextlost", {});
	assert.match(errorText(ui), /stopped unexpectedly/);
	assert.equal(ui.ids["model-viewer-error"].hidden, false);
	assert.equal(ui.ids["model-viewer-canvas"].hidden, true);
	assert.equal(geometry.disposed, true, "geometry disposed on context loss");
	assert.deepEqual(snapshotDownload(ui.download), before, "download untouched");
	viewer.dispose();
});

test("default renderer frames Z-up and disposes its canvas and resources", async () => {
	const ui = makeUi();
	const fake = makeFakeModules();
	const geometry = fakeGeometry();
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		importModule: fake.importer,
		parseSTL: async () => geometry,
	});
	await viewer.load(new Uint8Array([1]));
	assert.equal(ui.ids["model-viewer-size"].textContent, "Size: 10.0 × 20.0 × 30.0 mm");
	const canvas = ui.ids["model-viewer-canvas"].children[0];
	assert.ok(canvas, "canvas appended");
	assert.equal(canvas.getAttribute("aria-label"), "3D model preview");
	assert.deepEqual(
		[fake.state.camera.up.x, fake.state.camera.up.y, fake.state.camera.up.z],
		[0, 0, 1],
		"Z must be up",
	);
	assert.ok(fake.state.renderer.renders > 0, "scene rendered");
	const updatesBeforeReset = fake.state.controls.updates;
	ui.ids["model-viewer-reset"].dispatch("click");
	assert.ok(fake.state.controls.updates > updatesBeforeReset, "Reset view restores the framed view");
	viewer.dispose();
	assert.equal(fake.state.renderer.disposed, true, "WebGL renderer disposed");
	assert.equal(fake.state.controls.disposed, true, "OrbitControls disposed");
	assert.equal(geometry.disposed, true, "geometry disposed");
	assert.equal(ui.ids["model-viewer-canvas"].children.length, 0, "canvas removed");
});

test("dispose aborts in-flight fetch, releases resources and ignores late results", async () => {
	const ui = makeUi();
	const log = [];
	const pending = deferred();
	const signals = [];
	const fetch = (url, options) => {
		signals.push(options.signal);
		return pending.promise;
	};
	const viewer = mountViewer(ui.root, {
		document: ui.doc,
		window: ui.win,
		fetch,
		renderer: makeFakeRenderer(log),
		parseSTL: async () => fakeGeometry(),
	});
	await viewer.load(new Uint8Array([1]));
	assert.equal(log.filter((entry) => entry.type === "setGeometry").length, 1);
	ui.ids["model-viewer-reset"].dispatch("click");
	assert.equal(log.filter((entry) => entry.type === "resetView").length, 1);

	const inFlight = viewer.load("/models/assets/v1/next.stl");
	assert.equal(signals.length, 1);
	assert.equal(signals[0].aborted, false);
	viewer.dispose();
	assert.equal(signals[0].aborted, true, "dispose aborts the in-flight fetch");
	assert.equal(log.filter((entry) => entry.type === "dispose").length, 1, "renderer disposed once");
	ui.ids["model-viewer-reset"].dispatch("click");
	assert.equal(
		log.filter((entry) => entry.type === "resetView").length,
		1,
		"reset listener removed on dispose",
	);
	viewer.dispose();
	assert.equal(log.filter((entry) => entry.type === "dispose").length, 1, "dispose is idempotent");

	const errorBefore = errorText(ui);
	pending.resolve(fakeResponse(new Uint8Array([2])));
	await inFlight;
	assert.equal(
		log.filter((entry) => entry.type === "setGeometry").length,
		1,
		"late response after dispose must not set geometry",
	);
	assert.equal(errorText(ui), errorBefore);
});

let passed = 0;
for (const [name, fn] of tests) {
	await fn();
	passed += 1;
	console.log(`ok ${passed} - ${name}`);
}
console.log(`${passed} model_viewer tests passed`);
