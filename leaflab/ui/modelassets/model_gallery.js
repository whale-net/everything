// First-party STL thumbnail gallery for the LeafLab models list page.
//
// mountGallery(root, deps?) observes the card thumbnails under root, parses
// each visible card's STL once, renders it with one shared WebGLRenderer into
// an offscreen canvas, and copies the frame into the card's 2D canvas. A
// module or WebGL failure hides every thumbnail and leaves the text cards
// untouched; a single model failure hides only that card's thumbnail. deps is
// optional and carries overrides for Node tests: importModule, fetch,
// document, window, IntersectionObserver, scheduleIdle, createRenderer.

const THUMB_WIDTH = 320;
const THUMB_HEIGHT = 240;
const THUMB_SELECTOR = "[data-model-thumb]";

function thumbElements(root) {
	const found =
		typeof root.querySelectorAll === "function"
			? root.querySelectorAll(THUMB_SELECTOR)
			: [];
	return Array.from(found || []);
}

function attr(el, name) {
	if (!el || typeof el !== "object") {
		return "";
	}
	if (typeof el.getAttribute === "function") {
		const value = el.getAttribute(name);
		if (value) {
			return String(value);
		}
	}
	const camel = name
		.replace(/^data-/, "")
		.replace(/-([a-z])/g, (_, c) => c.toUpperCase());
	return String(el.dataset?.[camel] ?? "").trim();
}

function hasAttr(el, name) {
	if (!el || typeof el !== "object") {
		return false;
	}
	if (typeof el.hasAttribute === "function") {
		return el.hasAttribute(name);
	}
	const camel = name
		.replace(/^data-/, "")
		.replace(/-([a-z])/g, (_, c) => c.toUpperCase());
	return Boolean(
		Object.prototype.hasOwnProperty.call(el.attrs || {}, name) ||
			(el.dataset && Object.prototype.hasOwnProperty.call(el.dataset, camel)),
	);
}

function findCanvas(thumb) {
	if (typeof thumb.querySelector === "function") {
		const found = thumb.querySelector("[data-model-canvas]");
		if (found) {
			return found;
		}
	}
	for (const child of thumb.children || []) {
		if (hasAttr(child, "data-model-canvas")) {
			return child;
		}
	}
	return null;
}

function findFallback(thumb) {
	if (typeof thumb.querySelector === "function") {
		const found = thumb.querySelector("[data-model-fallback]");
		if (found) {
			return found;
		}
	}
	for (const child of thumb.children || []) {
		if (hasAttr(child, "data-model-fallback")) {
			return child;
		}
	}
	return null;
}

async function fetchSTL(fetchImpl, url) {
	if (typeof fetchImpl !== "function") {
		throw new Error("fetch unavailable");
	}
	const response = await fetchImpl(url, {
		method: "GET",
		credentials: "same-origin",
		redirect: "follow",
		headers: { Accept: "model/stl, application/octet-stream" },
	});
	if (!response || !response.ok) {
		throw new Error(`unexpected status ${response?.status ?? "unknown"}`);
	}
	const contentType = String(
		response.headers?.get?.("content-type") || "",
	).toLowerCase();
	if (contentType && !/stl|octet-stream/.test(contentType)) {
		throw new Error(`unexpected content type ${contentType}`);
	}
	return response.arrayBuffer();
}

function createSharedRenderer({ THREE, doc, onContextLost }) {
	if (!doc || typeof doc.createElement !== "function") {
		throw new Error("no document");
	}
	const canvas = doc.createElement("canvas");
	canvas.width = THUMB_WIDTH;
	canvas.height = THUMB_HEIGHT;
	const renderer = new THREE.WebGLRenderer({
		canvas,
		antialias: true,
		alpha: true,
		preserveDrawingBuffer: true,
	});
	if (!renderer) {
		throw new Error("WebGL unavailable");
	}
	renderer.setPixelRatio?.(1);
	renderer.setSize?.(THUMB_WIDTH, THUMB_HEIGHT, false);

	const scene = new THREE.Scene();
	const camera = new THREE.PerspectiveCamera(45, THUMB_WIDTH / THUMB_HEIGHT, 0.1, 2000);
	camera.up.set(0, 0, 1);

	const hemisphere = new THREE.HemisphereLight(0xffffff, 0x444444, 1.2);
	const directional = new THREE.DirectionalLight(0xffffff, 1.6);
	scene.add(hemisphere);
	scene.add(directional);
	scene.add(directional.target);

	const material = new THREE.MeshStandardMaterial({
		color: 0x2563eb,
		roughness: 0.55,
		metalness: 0.05,
		side: THREE.DoubleSide,
	});
	const mesh = new THREE.Mesh(undefined, material);
	scene.add(mesh);

	const onLost = (event) => {
		event?.preventDefault?.();
		onContextLost?.();
	};
	canvas.addEventListener?.("webglcontextlost", onLost, false);

	const renderGeometry = (geometry) => {
		mesh.geometry = geometry;
		if (!geometry.attributes?.normal && typeof geometry.computeVertexNormals === "function") {
			geometry.computeVertexNormals();
		}
		geometry.computeBoundingBox?.();
		geometry.computeBoundingSphere?.();
		const box = geometry.boundingBox;
		if (!box || !box.min || !box.max) {
			throw new Error("geometry has no bounds");
		}
		const center = new THREE.Vector3();
		box.getCenter(center);
		const half = new THREE.Vector3();
		box.getSize(half);
		half.multiplyScalar(0.5);
		const radius = Math.max(
			geometry.boundingSphere?.radius ?? 0,
			half.length(),
			1,
		);
		const halfFov = (camera.fov / 2) * (Math.PI / 180);
		const halfWidthFov = Math.atan(Math.tan(halfFov) * (camera.aspect || 1));
		const distance = (radius / Math.sin(Math.min(halfFov, halfWidthFov))) * 1.15;
		const direction = new THREE.Vector3(1, -1.15, 0.9).normalize();
		camera.position.copy(center).add(direction.multiplyScalar(distance));
		camera.near = Math.max(0.1, radius / 100);
		camera.far = Math.max(100, distance * 50);
		camera.lookAt?.(center);
		camera.updateProjectionMatrix?.();
		directional.position
			.copy(center)
			.add(new THREE.Vector3(radius, -radius, radius * 1.5));
		directional.target.position.copy(center);
		directional.target.updateMatrixWorld?.();
		renderer.render(scene, camera);
		return canvas;
	};

	return {
		canvas,
		renderer,
		renderGeometry,
		dispose() {
			canvas.removeEventListener?.("webglcontextlost", onLost, false);
			directional.dispose?.();
			hemisphere.dispose?.();
			material.dispose?.();
			renderer.dispose?.();
		},
	};
}

export function mountGallery(root, deps = {}) {
	if (!root || typeof root !== "object") {
		throw new Error("mountGallery: root is required");
	}
	const doc =
		deps.document ||
		root.ownerDocument ||
		(typeof document !== "undefined" ? document : null);
	const win =
		deps.window ||
		doc?.defaultView ||
		(typeof window !== "undefined" ? window : null);
	const scheduleIdle =
		deps.scheduleIdle ||
		((fn) => {
			const ric =
				win?.requestIdleCallback ||
				(typeof globalThis !== "undefined" ? globalThis.requestIdleCallback : null);
			if (typeof ric === "function") {
				ric(fn, { timeout: 1000 });
			} else {
				setTimeout(fn, 0);
			}
		});

	const thumbs = [];
	const byElement = new Map();
	for (const el of thumbElements(root)) {
		const id = attr(el, "data-model-id");
		const url = attr(el, "data-stl-url");
		const canvas = findCanvas(el);
		const fallback = findFallback(el);
		const thumb = { el, id, url, canvas, fallback };
		thumbs.push(thumb);
		byElement.set(el, thumb);
	}

	let disposed = false;
	let globalFailure = false;
	let modules = null;
	let shared = null;
	let observer = null;
	let pumping = false;
	const queue = [];
	const queued = new Set();
	const done = new Set();
	const failed = new Set();
	const geometryCache = new Map();

	const hideThumb = (thumb) => {
		thumb.el.hidden = true;
		if (thumb.canvas) {
			thumb.canvas.hidden = true;
		}
	};

	const hideAllPreviews = () => {
		globalFailure = true;
		queue.length = 0;
		queued.clear();
		for (const thumb of thumbs) {
			hideThumb(thumb);
		}
	};

	const disposeRenderer = () => {
		if (!shared) {
			return;
		}
		const current = shared;
		shared = null;
		try {
			current.dispose();
		} catch (_) {
			// Best-effort cleanup on pagehide.
		}
	};

	const disposeGeometries = () => {
		for (const geometry of geometryCache.values()) {
			try {
				geometry.dispose?.();
			} catch (_) {
				// Best-effort cleanup on pagehide.
			}
		}
		geometryCache.clear();
	};

	const renderThumb = (thumb, geometry) => {
		const frameCanvas = shared.renderGeometry(geometry);
		const canvas = thumb.canvas;
		if (!canvas) {
			throw new Error("no card canvas");
		}
		if (!canvas.width) {
			canvas.width = THUMB_WIDTH;
		}
		if (!canvas.height) {
			canvas.height = THUMB_HEIGHT;
		}
		const ctx = typeof canvas.getContext === "function" ? canvas.getContext("2d") : null;
		if (!ctx || typeof ctx.drawImage !== "function") {
			throw new Error("no 2D canvas context");
		}
		ctx.clearRect?.(0, 0, THUMB_WIDTH, THUMB_HEIGHT);
		ctx.drawImage(frameCanvas, 0, 0, THUMB_WIDTH, THUMB_HEIGHT);
		canvas.hidden = false;
		if (thumb.fallback) {
			thumb.fallback.hidden = true;
		}
	};

	const loadGeometry = async (thumb) => {
		const key = thumb.id || thumb.url;
		if (geometryCache.has(key)) {
			return geometryCache.get(key);
		}
		const bytes = await fetchSTL(deps.fetch || globalThis.fetch, thumb.url);
		if (disposed || globalFailure) {
			throw new Error("gallery stopped");
		}
		const loader = new modules.STLLoader();
		const geometry = loader.parse(bytes);
		if (!geometry) {
			throw new Error("STL parse produced no geometry");
		}
		geometryCache.set(key, geometry);
		return geometry;
	};

	const processNext = async () => {
		const thumb = queue.shift();
		if (!thumb) {
			return;
		}
		queued.delete(thumb.id);
		if (disposed || globalFailure || done.has(thumb.id) || failed.has(thumb.id)) {
			return;
		}
		try {
			const geometry = await loadGeometry(thumb);
			if (disposed || globalFailure) {
				return;
			}
			renderThumb(thumb, geometry);
			done.add(thumb.id);
		} catch (_) {
			if (disposed || globalFailure) {
				return;
			}
			failed.add(thumb.id);
			hideThumb(thumb);
		}
	};

	const pump = () => {
		if (pumping || disposed || globalFailure || queue.length === 0) {
			return;
		}
		pumping = true;
		scheduleIdle(async () => {
			try {
				await processNext();
			} finally {
				pumping = false;
				if (!disposed && !globalFailure && queue.length > 0) {
					pump();
				}
			}
		});
	};

	const enqueue = (thumb) => {
		if (disposed || globalFailure) {
			return;
		}
		if (!thumb || !thumb.el || !thumb.url) {
			return;
		}
		const key = thumb.id || thumb.url;
		if (done.has(key) || queued.has(key) || failed.has(key)) {
			return;
		}
		queued.add(key);
		queue.push(thumb);
		pump();
	};

	const startObserving = () => {
		const ObserverClass =
			deps.IntersectionObserver ||
			win?.IntersectionObserver ||
			(typeof globalThis !== "undefined" ? globalThis.IntersectionObserver : null);
		if (typeof ObserverClass !== "function") {
			for (const thumb of thumbs) {
				enqueue(thumb);
			}
			return;
		}
		observer = new ObserverClass(
			(entries) => {
				for (const entry of entries || []) {
					if (!entry?.isIntersecting) {
						continue;
					}
					const thumb = byElement.get(entry.target);
					if (!thumb) {
						continue;
					}
					observer?.unobserve?.(entry.target);
					enqueue(thumb);
				}
			},
			{ rootMargin: "100px" },
		);
		for (const thumb of thumbs) {
			observer.observe(thumb.el);
		}
	};

	const ready = (async () => {
		try {
			const importer = deps.importModule || ((specifier) => import(specifier));
			const [three, stl] = await Promise.all([
				importer("./three.module.min.js"),
				importer("./STLLoader.js"),
			]);
			if (disposed) {
				return;
			}
			modules = { THREE: three, STLLoader: stl.STLLoader };
			shared = deps.createRenderer
				? await deps.createRenderer({
						THREE: modules.THREE,
						document: doc,
						window: win,
						onContextLost: () => {
							if (!disposed) {
								hideAllPreviews();
								disposeRenderer();
							}
						},
					})
				: createSharedRenderer({
						THREE: modules.THREE,
						doc,
						onContextLost: () => {
							if (!disposed) {
								hideAllPreviews();
								disposeRenderer();
							}
						},
					});
			if (disposed) {
				disposeRenderer();
				return;
			}
			if (!shared) {
				throw new Error("no renderer");
			}
		} catch (_) {
			if (!disposed) {
				hideAllPreviews();
			}
			return;
		}
		startObserving();
	})();

	const onPageHide = () => dispose();
	win?.addEventListener?.("pagehide", onPageHide);

	function dispose() {
		if (disposed) {
			return;
		}
		disposed = true;
		win?.removeEventListener?.("pagehide", onPageHide);
		observer?.disconnect?.();
		observer = null;
		queue.length = 0;
		queued.clear();
		disposeGeometries();
		disposeRenderer();
	}

	return { ready, dispose };
}

let activeGallery = null;

function bootGallery() {
	if (typeof document === "undefined") {
		return null;
	}
	if (!thumbElements(document).length) {
		return null;
	}
	return mountGallery(document);
}

if (typeof document !== "undefined" && typeof window !== "undefined") {
	activeGallery = bootGallery();
}

export function mountedGallery() {
	return activeGallery;
}
