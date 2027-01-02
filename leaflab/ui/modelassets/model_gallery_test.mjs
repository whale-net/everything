// Node tests for model_gallery.js with an injectable fake renderer and fake DOM.
import assert from "node:assert/strict";
import { mountGallery } from "./model_gallery.js";

const tests = [];
const test = (name, fn) => tests.push([name, fn]);

function makeElement(tag = "div") {
	const listeners = new Map();
	const el = {
		tagName: tag.toUpperCase(),
		hidden: false,
		width: 0,
		height: 0,
		children: [],
		attrs: {},
		dataset: {},
		parentNode: null,
		setAttribute(name, value) {
			this.attrs[name] = String(value);
			if (name.startsWith("data-")) {
				const camel = name
					.slice(5)
					.replace(/-([a-z])/g, (_, c) => c.toUpperCase());
				this.dataset[camel] = String(value);
			}
		},
		getAttribute(name) {
			return Object.prototype.hasOwnProperty.call(this.attrs, name)
				? this.attrs[name]
				: null;
		},
		hasAttribute(name) {
			return Object.prototype.hasOwnProperty.call(this.attrs, name);
		},
		appendChild(child) {
			child.parentNode = this;
			this.children.push(child);
			return child;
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
		querySelector(selector) {
			const match = /^\[([a-z0-9-]+)\]$/.exec(selector);
			if (!match) {
				return null;
			}
			const attr = match[1];
			const stack = [...this.children];
			while (stack.length) {
				const node = stack.shift();
				if (node.hasAttribute?.(attr)) {
					return node;
				}
				stack.push(...(node.children || []));
			}
			return null;
		},
	};
	return el;
}

function makeThumb(id, url) {
	const thumb = makeElement("figure");
	thumb.setAttribute("data-model-thumb", "");
	thumb.setAttribute("data-model-id", id);
	thumb.setAttribute("data-stl-url", url);
	const canvas = makeElement("canvas");
	canvas.setAttribute("data-model-canvas", "");
	canvas.width = 640;
	canvas.height = 480;
	canvas.hidden = true;
	const draws = [];
	const ctx = {
		draws,
		cleared: 0,
		clearRect() {
			this.cleared += 1;
		},
		drawImage(source, x, y, width, height) {
			draws.push({ source, x, y, width, height });
		},
	};
	canvas.getContext = (kind) => (kind === "2d" ? ctx : null);
	const fallback = makeElement("div");
	fallback.setAttribute("data-model-fallback", "");
	thumb.appendChild(canvas);
	thumb.appendChild(fallback);
	return { thumb, canvas, ctx, fallback };
}

function makeRoot(thumbs) {
	return {
		querySelectorAll(selector) {
			if (selector === "[data-model-thumb]") {
				return thumbs.map((t) => t.thumb);
			}
			return [];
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

function fakeResponse(bytes = new Uint8Array([1, 2, 3])) {
	return {
		ok: true,
		status: 200,
		headers: {
			get(name) {
				return String(name).toLowerCase() === "content-type" ? "model/stl" : null;
			},
		},
		async arrayBuffer() {
			return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
		},
	};
}

function makeFakeModules({ webglThrows = false } = {}) {
	const state = {
		rendererCount: 0,
		renders: 0,
		parses: 0,
		renderers: [],
		geometries: [],
	};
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
	class Scene {
		constructor() {
			this.children = [];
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
			this.lookAtTarget = null;
		}
		lookAt(target) {
			this.lookAtTarget = target;
		}
		add() {}
		updateProjectionMatrix() {}
	}
	class Light {
		constructor() {
			this.position = new Vector3();
			this.target = {
				position: new Vector3(),
				updateMatrixWorld() {},
				dispose() {},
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
		constructor(options = {}) {
			this.options = options;
			this.disposed = false;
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
	class WebGLRenderer {
		constructor(options) {
			if (webglThrows) {
				throw new Error("WebGL unavailable");
			}
			this.options = options;
			this.renders = 0;
			this.disposed = false;
			state.rendererCount += 1;
			state.renderers.push(this);
		}
		render() {
			this.renders += 1;
			state.renders += 1;
		}
		setPixelRatio() {}
		setSize() {}
		dispose() {
			this.disposed = true;
		}
	}
	class STLLoader {
		parse() {
			state.parses += 1;
			const geometry = fakeGeometry();
			state.geometries.push(geometry);
			return geometry;
		}
	}
	const THREE = {
		Vector3,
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
		WebGLRenderer,
		DoubleSide: 2,
	};
	const importModule = async (specifier) => {
		if (specifier.includes("three.module")) {
			return THREE;
		}
		if (specifier.includes("STLLoader")) {
			return { STLLoader };
		}
		throw new Error("unexpected import: " + specifier);
	};
	return { importModule, state };
}

function makeObserver() {
	const instances = [];
	class FakeIntersectionObserver {
		constructor(callback, options) {
			this.callback = callback;
			this.options = options;
			this.targets = new Set();
			this.disconnected = false;
			instances.push(this);
		}
		observe(target) {
			this.targets.add(target);
		}
		unobserve(target) {
			this.targets.delete(target);
		}
		disconnect() {
			this.disconnected = true;
			this.targets.clear();
		}
		trigger(targets) {
			this.callback(
				targets.map((target) => ({ target, isIntersecting: true })),
			);
		}
	}
	return { FakeIntersectionObserver, instances };
}

function makeWindow() {
	const listeners = new Map();
	return {
		listeners,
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
			for (const fn of [...(listeners.get(type) || [])]) {
				fn(event);
			}
		},
	};
}

function makeHarness({ thumbs, observer, modules, fetch, window: win, docCreate } = {}) {
	const created = [];
	const doc = {
		createElement(tag) {
			const el = makeElement(tag);
			created.push(el);
			if (docCreate) {
				return docCreate(el);
			}
			return el;
		},
	};
	const window = win || makeWindow();
	const deps = {
		document: doc,
		window,
		importModule: modules ? modules.importModule : makeFakeModules().importModule,
		fetch: fetch || (async () => fakeResponse()),
		IntersectionObserver: observer ? observer.FakeIntersectionObserver : makeObserver().FakeIntersectionObserver,
		scheduleIdle: (fn) => setTimeout(fn, 0),
	};
	return { doc, window, deps, created };
}

async function waitFor(predicate, timeout = 1000) {
	const start = Date.now();
	while (!predicate()) {
		if (Date.now() - start > timeout) {
			throw new Error("timed out waiting for gallery");
		}
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

test("renders only visible cards and copies frames into their 2D canvases", async () => {
	const a = makeThumb("a", "/models/assets/v1/a.stl");
	const b = makeThumb("b", "/models/assets/v1/b.stl");
	const c = makeThumb("c", "/models/assets/v1/c.stl");
	const observer = makeObserver();
	const modules = makeFakeModules();
	const fetched = [];
	const fetch = async (url) => {
		fetched.push(url);
		return fakeResponse();
	};
	const { deps, created, window } = makeHarness({
		thumbs: [a, b, c],
		observer,
		modules,
		fetch,
	});
	const gallery = mountGallery(makeRoot([a, b, c]), deps);
	await gallery.ready;
	assert.equal(observer.instances.length, 1, "one IntersectionObserver");
	assert.equal(observer.instances[0].targets.size, 3, "all thumbnails observed");

	observer.instances[0].trigger([a.thumb, b.thumb]);
	await waitFor(() => a.ctx.draws.length === 1 && b.ctx.draws.length === 1);

	for (const card of [a, b]) {
		assert.equal(card.thumb.hidden, false, "visible card stays visible");
		assert.equal(card.canvas.hidden, false, "rendered canvas shown");
		assert.equal(card.fallback.hidden, true, "fallback hidden after draw");
		assert.equal(card.ctx.cleared, 1);
		assert.deepEqual(
			{ x: card.ctx.draws[0].x, y: card.ctx.draws[0].y, w: card.ctx.draws[0].width, h: card.ctx.draws[0].height },
			{ x: 0, y: 0, w: 640, h: 480 },
		);
	}
	assert.equal(a.ctx.draws[0].source, b.ctx.draws[0].source, "frames copied from one shared canvas");
	assert.equal(created.length, 1, "one offscreen WebGL canvas");
	assert.equal(created[0], a.ctx.draws[0].source, "drawImage copies the offscreen canvas");

	assert.equal(c.canvas.hidden, true, "offscreen card not rendered");
	assert.equal(c.fallback.hidden, false, "offscreen card keeps fallback");
	assert.equal(c.ctx.draws.length, 0);
	assert.deepEqual(fetched, ["/models/assets/v1/a.stl", "/models/assets/v1/b.stl"]);
	assert.equal(modules.state.parses, 2);

	window.dispatch("pagehide");
	gallery.dispose();
});

test("uses a single shared WebGLRenderer across every card", async () => {
	const thumbs = [
		makeThumb("a", "/models/assets/v1/a.stl"),
		makeThumb("b", "/models/assets/v1/b.stl"),
		makeThumb("c", "/models/assets/v1/c.stl"),
	];
	const observer = makeObserver();
	const modules = makeFakeModules();
	const { deps, created } = makeHarness({
		thumbs,
		observer,
		modules,
		fetch: async () => fakeResponse(),
	});
	const gallery = mountGallery(makeRoot(thumbs), deps);
	await gallery.ready;
	observer.instances[0].trigger(thumbs.map((t) => t.thumb));
	await waitFor(() => thumbs.every((t) => t.ctx.draws.length === 1));
	assert.equal(modules.state.rendererCount, 1, "only one WebGLRenderer constructed");
	assert.equal(created.length, 1, "only one offscreen canvas created");
	assert.equal(modules.state.renders, 3, "each card rendered once");
	assert.equal(modules.state.parses, 3);
	gallery.dispose();
});

test("hides every thumbnail when a three.js module fails to import", async () => {
	const a = makeThumb("a", "/models/assets/v1/a.stl");
	const b = makeThumb("b", "/models/assets/v1/b.stl");
	const observer = makeObserver();
	const { deps } = makeHarness({
		thumbs: [a, b],
		observer,
		modules: {
			state: {},
			importModule: async () => {
				throw new Error("module blocked");
			},
		},
		fetch: async () => {
			throw new Error("should not fetch");
		},
	});
	const gallery = mountGallery(makeRoot([a, b]), deps);
	await gallery.ready;
	for (const card of [a, b]) {
		assert.equal(card.thumb.hidden, true, "thumbnail hidden");
		assert.equal(card.canvas.hidden, true, "canvas hidden");
	}
	assert.equal(observer.instances.length, 0, "no observer after module failure");
	gallery.dispose();
});

test("hides every thumbnail when WebGL is unavailable", async () => {
	const a = makeThumb("a", "/models/assets/v1/a.stl");
	const b = makeThumb("b", "/models/assets/v1/b.stl");
	const observer = makeObserver();
	const modules = makeFakeModules({ webglThrows: true });
	const { deps } = makeHarness({
		thumbs: [a, b],
		observer,
		modules,
		fetch: async () => fakeResponse(),
	});
	const gallery = mountGallery(makeRoot([a, b]), deps);
	await gallery.ready;
	for (const card of [a, b]) {
		assert.equal(card.thumb.hidden, true, "thumbnail hidden");
		assert.equal(card.canvas.hidden, true, "canvas hidden");
	}
	assert.equal(modules.state.rendererCount, 0, "no working renderer");
	gallery.dispose();
});

test("a per-model fetch failure hides only that card and keeps rendering others", async () => {
	const good = makeThumb("good", "/models/assets/v1/good.stl");
	const bad = makeThumb("bad", "/models/assets/v1/bad.stl");
	const after = makeThumb("after", "/models/assets/v1/after.stl");
	const observer = makeObserver();
	const modules = makeFakeModules();
	const fetch = async (url) => {
		if (url.includes("bad.stl")) {
			throw new Error("network down");
		}
		return fakeResponse();
	};
	const { deps } = makeHarness({
		thumbs: [good, bad, after],
		observer,
		modules,
		fetch,
	});
	const gallery = mountGallery(makeRoot([good, bad, after]), deps);
	await gallery.ready;
	observer.instances[0].trigger([good.thumb, bad.thumb, after.thumb]);
	await waitFor(() => good.ctx.draws.length === 1 && after.ctx.draws.length === 1 && bad.thumb.hidden);

	assert.equal(good.thumb.hidden, false);
	assert.equal(good.canvas.hidden, false);
	assert.equal(after.thumb.hidden, false);
	assert.equal(after.canvas.hidden, false);
	assert.equal(bad.thumb.hidden, true, "failed card thumbnail hidden");
	assert.equal(bad.canvas.hidden, true, "failed card canvas hidden");
	assert.equal(bad.ctx.draws.length, 0);
	gallery.dispose();
});

test("a per-model STL parse failure hides only that card", async () => {
	const good = makeThumb("good", "/models/assets/v1/good.stl");
	const bad = makeThumb("bad", "/models/assets/v1/bad.stl");
	const observer = makeObserver();
	const base = makeFakeModules();
	const modules = {
		state: base.state,
		importModule: async (specifier) => {
			if (specifier.includes("STLLoader")) {
				class FlakySTLLoader {
					parse(bytes) {
						if (new Uint8Array(bytes)[0] === 2) {
							throw new Error("bad stl");
						}
						return fakeGeometry();
					}
				}
				return { STLLoader: FlakySTLLoader };
			}
			return base.importModule(specifier);
		},
	};
	const fetch = async (url) =>
		url.includes("bad.stl")
			? fakeResponse(new Uint8Array([2]))
			: fakeResponse(new Uint8Array([1]));
	const { deps } = makeHarness({
		thumbs: [good, bad],
		observer,
		modules,
		fetch,
	});
	const gallery = mountGallery(makeRoot([good, bad]), deps);
	await gallery.ready;
	observer.instances[0].trigger([good.thumb, bad.thumb]);
	await waitFor(() => good.ctx.draws.length === 1 && bad.thumb.hidden);
	assert.equal(good.thumb.hidden, false);
	assert.equal(bad.thumb.hidden, true);
	gallery.dispose();
});

test("pagehide disposes the shared renderer and parsed geometries", async () => {
	const a = makeThumb("a", "/models/assets/v1/a.stl");
	const observer = makeObserver();
	const modules = makeFakeModules();
	const { deps, window } = makeHarness({
		thumbs: [a],
		observer,
		modules,
		fetch: async () => fakeResponse(),
	});
	const gallery = mountGallery(makeRoot([a]), deps);
	await gallery.ready;
	observer.instances[0].trigger([a.thumb]);
	await waitFor(() => a.ctx.draws.length === 1);
	assert.equal(modules.state.renderers[0].disposed, false);
	assert.equal(modules.state.geometries[0].disposed, false);

	window.dispatch("pagehide");
	assert.equal(modules.state.renderers[0].disposed, true, "renderer disposed on pagehide");
	assert.equal(modules.state.geometries[0].disposed, true, "geometry disposed on pagehide");
	assert.equal(observer.instances[0].disconnected, true, "observer disconnected on pagehide");
});


let passed = 0;
for (const [name, fn] of tests) {
	await fn();
	passed += 1;
	console.log(`ok ${passed} - ${name}`);
}
console.log(`${passed} model_gallery tests passed`);
