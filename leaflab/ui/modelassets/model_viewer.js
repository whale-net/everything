// First-party interactive 3D viewer for the LeafLab model detail page.
//
// mountViewer(element, deps?) mounts a viewer on the #model-viewer element and
// returns { load(urlOrBytes), resetView(), dispose() }. The heavy three.js
// modules are imported dynamically inside a try so a module failure leaves the
// server-rendered STL download link and fallback message usable. deps is
// optional and carries overrides for reuse and Node tests: fetch, importModule,
// parseSTL, renderer (instance or factory), document, window, location.

const FALLBACK_MESSAGE =
	"The interactive 3D preview could not load. The STL download above still works.";
const STALE_MESSAGE =
	"LeafLab was updated. Reload the page to see the current version.";
const MESSAGES = {
	webgl:
		"The interactive 3D preview is not available in this browser. The STL download still works.",
	signin:
		"Your sign-in has expired. Reload the page and sign in again. The STL download still works.",
	fetch:
		"The 3D preview could not be downloaded. Check your connection and reload the page. The STL download still works.",
	nonstl:
		"The 3D preview received an unexpected response. Reload the page and try again. The STL download still works.",
	parse:
		"The 3D preview could not read this model. The STL download still works.",
	contextLost:
		"The 3D preview stopped unexpectedly. Reload the page and try again. The STL download still works.",
	module: FALLBACK_MESSAGE,
	unknown:
		"The 3D preview could not be shown. The STL download still works.",
};

function viewerError(kind, message, cause) {
	const err = new Error(message || kind);
	err.viewerKind = kind;
	if (cause) {
		err.cause = cause;
	}
	return err;
}

function isBytes(value) {
	return (
		value instanceof ArrayBuffer ||
		(typeof ArrayBuffer !== "undefined" && ArrayBuffer.isView(value))
	);
}

function toArrayBuffer(value) {
	if (value instanceof ArrayBuffer) {
		return value;
	}
	if (ArrayBuffer.isView(value)) {
		return value.buffer.slice(
			value.byteOffset,
			value.byteOffset + value.byteLength,
		);
	}
	return value;
}

function findElement(element, id) {
	const selector = "#" + id;
	if (element && typeof element.querySelector === "function") {
		try {
			const found = element.querySelector(selector);
			if (found) {
				return found;
			}
		} catch (_) {
			// Not a DOM element in tests.
		}
	}
	const doc =
		element?.ownerDocument ||
		(typeof document !== "undefined" ? document : null);
	if (doc && typeof doc.getElementById === "function") {
		return doc.getElementById(id);
	}
	return null;
}

function formatSize(size) {
	const one = (n) => n.toFixed(1);
	return `${one(size.x)} × ${one(size.y)} × ${one(size.z)} mm`;
}

function measureGeometry(geometry, THREE) {
	if (!geometry || typeof geometry !== "object") {
		throw viewerError("parse", "no geometry");
	}
	if (typeof geometry.computeBoundingBox === "function") {
		geometry.computeBoundingBox();
	}
	let box = geometry.boundingBox;
	if (
		(!box || !box.min || !box.max) &&
		THREE &&
		THREE.Box3 &&
		geometry.attributes?.position &&
		typeof THREE.Box3.prototype.setFromBufferAttribute === "function"
	) {
		box = new THREE.Box3().setFromBufferAttribute(geometry.attributes.position);
	}
	if (!box || !box.min || !box.max) {
		throw viewerError("parse", "geometry has no bounds");
	}
	const dx = box.max.x - box.min.x;
	const dy = box.max.y - box.min.y;
	const dz = box.max.z - box.min.z;
	if (
		![dx, dy, dz].every(Number.isFinite) ||
		(dx <= 0 && dy <= 0 && dz <= 0)
	) {
		throw viewerError("parse", "geometry has no extent");
	}
	return { x: dx, y: dy, z: dz };
}

function readCSSColor(raw, THREE, doc, fallbackHex) {
	if (!raw) {
		return new THREE.Color(fallbackHex);
	}
	if (doc && typeof doc.createElement === "function") {
		try {
			const probe = doc.createElement("canvas");
			probe.width = 1;
			probe.height = 1;
			const ctx = typeof probe.getContext === "function" ? probe.getContext("2d") : null;
			if (ctx) {
				ctx.fillStyle = "#010203";
				ctx.fillStyle = raw;
				if (String(ctx.fillStyle).toLowerCase() !== "#010203") {
					ctx.fillRect(0, 0, 1, 1);
					const data = ctx.getImageData(0, 0, 1, 1).data;
					const color = new THREE.Color();
					color.setRGB(
						data[0] / 255,
						data[1] / 255,
						data[2] / 255,
						THREE.SRGBColorSpace,
					);
					return color;
				}
			}
		} catch (_) {
			// Fall back to three's own colour parser below.
		}
	}
	try {
		return new THREE.Color(raw);
	} catch (_) {
		return new THREE.Color(fallbackHex);
	}
}

function cssVar(doc, win, name) {
	if (!doc || !win || typeof win.getComputedStyle !== "function") {
		return "";
	}
	const root = doc.documentElement;
	if (!root) {
		return "";
	}
	const value = win.getComputedStyle(root).getPropertyValue(name);
	return String(value || "").trim();
}

function createDefaultRenderer({ container, doc, win, THREE, OrbitControls, onContextLost }) {
	if (!doc || !container || typeof doc.createElement !== "function") {
		throw viewerError("webgl", "no document");
	}
	if (!container.clientHeight && container.style) {
		const wide = win?.matchMedia?.("(min-width: 640px)")?.matches;
		container.style.height = wide ? "24rem" : "18rem";
	}
	const canvas = doc.createElement("canvas");
	let webgl;
	try {
		webgl = new THREE.WebGLRenderer({ canvas, antialias: true });
	} catch (err) {
		throw viewerError("webgl", "WebGL unavailable", err);
	}
	if (!webgl) {
		throw viewerError("webgl", "WebGL unavailable");
	}

	const scene = new THREE.Scene();
	const camera = new THREE.PerspectiveCamera(45, 1, 0.1, 2000);
	camera.up.set(0, 0, 1);
	const controls = new OrbitControls(camera, canvas);
	controls.enableDamping = false;
	controls.enablePan = true;
	controls.enableZoom = true;
	controls.enableRotate = true;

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

	let mesh = null;
	let geometry = null;
	let frame = null;
	let disposed = false;
	let contextLost = false;
	let resizeObserver = null;
	let themeObserver = null;

	canvas.style.display = "block";
	canvas.style.width = "100%";
	canvas.style.height = "100%";
	canvas.setAttribute("aria-label", "3D model preview");
	container.appendChild(canvas);

	const readColors = () => ({
		background: readCSSColor(
			cssVar(doc, win, "--color-base-100"),
			THREE,
			doc,
			"#ffffff",
		),
		model: readCSSColor(
			cssVar(doc, win, "--color-primary"),
			THREE,
			doc,
			"#2563eb",
		),
		foreground: readCSSColor(
			cssVar(doc, win, "--color-base-content"),
			THREE,
			doc,
			"#111111",
		),
	});

	const applyColors = () => {
		const colors = readColors();
		scene.background = colors.background;
		material.color.copy(colors.model);
		hemisphere.color.copy(colors.foreground);
		hemisphere.groundColor.copy(colors.background);
		directional.color.copy(colors.foreground);
		renderOnce();
	};

	const renderOnce = () => {
		if (disposed || contextLost) {
			return;
		}
		try {
			webgl.render(scene, camera);
		} catch (err) {
			void err;
			contextLost = true;
			onContextLost?.();
		}
	};

	const containerWidth = () => {
		const width =
			container.clientWidth ||
			(container.getBoundingClientRect?.().width ?? 1);
		return Math.max(1, Math.round(width || 1));
	};
	const containerHeight = () => {
		const height =
			container.clientHeight ||
			(container.getBoundingClientRect?.().height ?? 1);
		return Math.max(1, Math.round(height || 1));
	};

	const resize = () => {
		if (disposed) {
			return;
		}
		const width = containerWidth();
		const height = containerHeight();
		webgl.setPixelRatio(Math.min(win?.devicePixelRatio || 1, 2));
		webgl.setSize(width, height, false);
		camera.aspect = width / height;
		camera.updateProjectionMatrix();
		renderOnce();
	};

	const frameModel = () => {
		if (!geometry) {
			return;
		}
		geometry.computeBoundingBox?.();
		geometry.computeBoundingSphere?.();
		const box = geometry.boundingBox;
		if (!box || !box.min || !box.max) {
			return;
		}
		const center = new THREE.Vector3();
		box.getCenter(center);
		const halfDiagonal = new THREE.Vector3();
		box.getSize(halfDiagonal);
		halfDiagonal.multiplyScalar(0.5);
		const radius = Math.max(
			geometry.boundingSphere?.radius ?? 0,
			halfDiagonal.length(),
			1,
		);
		const halfFov = (camera.fov / 2) * (Math.PI / 180);
		const halfWidthFov = Math.atan(Math.tan(halfFov) * (camera.aspect || 1));
		const distance =
			(radius / Math.sin(Math.min(halfFov, halfWidthFov))) * 1.15;
		const direction = new THREE.Vector3(1, -1.15, 0.9).normalize();
		const position = center.clone().add(direction.multiplyScalar(distance));
		frame = { center, position, radius, distance };

		directional.position
			.copy(center)
			.add(new THREE.Vector3(radius, -radius, radius * 1.5));
		directional.target.position.copy(center);
		directional.target.updateMatrixWorld?.();
		resetView();
	};

	const resetView = () => {
		if (!frame) {
			return;
		}
		camera.up.set(0, 0, 1);
		camera.position.copy(frame.position);
		camera.near = Math.max(0.1, frame.radius / 100);
		camera.far = Math.max(100, frame.distance * 50);
		camera.updateProjectionMatrix();
		controls.target.copy(frame.center);
		controls.update();
		renderOnce();
	};

	const clearGeometry = () => {
		if (mesh) {
			scene.remove(mesh);
		}
		if (geometry) {
			geometry.dispose?.();
		}
		mesh = null;
		geometry = null;
		frame = null;
		renderOnce();
	};

	const setGeometry = (next) => {
		if (disposed) {
			return;
		}
		clearGeometry();
		if (!next) {
			return;
		}
		geometry = next;
		if (!geometry.attributes?.normal && typeof geometry.computeVertexNormals === "function") {
			geometry.computeVertexNormals();
		}
		mesh = new THREE.Mesh(geometry, material);
		scene.add(mesh);
		frameModel();
	};

	const onLost = (event) => {
		event?.preventDefault?.();
		contextLost = true;
		onContextLost?.();
	};
	canvas.addEventListener?.("webglcontextlost", onLost, false);

	if (typeof ResizeObserver === "function") {
		resizeObserver = new ResizeObserver(() => resize());
		resizeObserver.observe(container);
	} else {
		win?.addEventListener?.("resize", resize);
	}
	if (doc.documentElement && typeof MutationObserver === "function") {
		themeObserver = new MutationObserver(() => applyColors());
		themeObserver.observe(doc.documentElement, {
			attributes: true,
			attributeFilter: ["data-theme"],
		});
	}
	controls.addEventListener?.("change", renderOnce);

	applyColors();
	resize();

	return {
		setGeometry,
		clearGeometry,
		resetView,
		resize,
		setTheme: applyColors,
		dispose() {
			if (disposed) {
				return;
			}
			disposed = true;
			resizeObserver?.disconnect?.();
			themeObserver?.disconnect?.();
			win?.removeEventListener?.("resize", resize);
			canvas.removeEventListener?.("webglcontextlost", onLost, false);
			controls.removeEventListener?.("change", renderOnce);
			controls.dispose?.();
			clearGeometry();
			directional.dispose?.();
			hemisphere.dispose?.();
			material.dispose?.();
			webgl.dispose?.();
			canvas.remove?.();
			if (canvas.parentNode === container) {
				container.removeChild?.(canvas);
			}
		},
	};
}

export function mountViewer(element, deps = {}) {
	if (!element || typeof element !== "object") {
		throw new Error("mountViewer: element is required");
	}
	const doc =
		deps.document ||
		element.ownerDocument ||
		(typeof document !== "undefined" ? document : null);
	const win =
		deps.window ||
		doc?.defaultView ||
		(typeof window !== "undefined" ? window : null);

	const statusEl = findElement(element, "model-viewer-status");
	const canvasHost = findElement(element, "model-viewer-canvas");
	const sizeEl = findElement(element, "model-viewer-size");
	const resetBtn = findElement(element, "model-viewer-reset");
	const resetWrap = findElement(element, "model-viewer-reset-wrap");
	const errorEl = findElement(element, "model-viewer-error");
	const errorWrap = findElement(element, "model-viewer-error-wrap");

	let generation = 0;
	let controller = null;
	let disposed = false;
	let threeModules = null;
	let renderer = null;
	let resetHandler = null;

	const hideFallback = () => {
		const fallback =
			element.parentNode?.querySelector?.("#model-viewer-fallback") ||
			doc?.getElementById?.("model-viewer-fallback") ||
			null;
		if (fallback) {
			fallback.hidden = true;
		}
	};

	const showLoading = () => {
		element.hidden = false;
		hideFallback();
		renderer?.resize?.();
		if (statusEl) {
			statusEl.textContent = "Loading 3D preview…";
			statusEl.hidden = false;
		}
		if (canvasHost) {
			canvasHost.hidden = false;
		}
		if (sizeEl) {
			sizeEl.hidden = true;
		}
		if (resetBtn) {
			resetBtn.hidden = true;
		}
		if (resetWrap) {
			resetWrap.hidden = true;
		}
		if (errorEl) {
			errorEl.hidden = true;
			errorEl.textContent = "";
		}
		if (errorWrap) {
			errorWrap.hidden = true;
		}
	};

	const showReady = (size) => {
		if (statusEl) {
			statusEl.hidden = true;
		}
		if (canvasHost) {
			canvasHost.hidden = false;
		}
		if (sizeEl) {
			sizeEl.textContent = `Size: ${formatSize(size)}`;
			sizeEl.hidden = false;
		}
		if (resetBtn) {
			resetBtn.hidden = false;
		}
		if (resetWrap) {
			resetWrap.hidden = false;
		}
		if (errorEl) {
			errorEl.hidden = true;
			errorEl.textContent = "";
		}
		if (errorWrap) {
			errorWrap.hidden = true;
		}
	};

	const showError = (message, { reload = false } = {}) => {
		if (canvasHost) {
			canvasHost.hidden = true;
		}
		if (sizeEl) {
			sizeEl.hidden = true;
		}
		if (resetBtn) {
			resetBtn.hidden = true;
		}
		if (resetWrap) {
			resetWrap.hidden = true;
		}
		if (statusEl) {
			statusEl.hidden = true;
		}
		if (element) {
			element.hidden = false;
		}
		if (!errorEl) {
			return;
		}
		errorEl.textContent = "";
		if (doc && typeof doc.createElement === "function") {
			const text = doc.createElement("span");
			text.textContent = message;
			errorEl.appendChild(text);
			if (reload) {
				const button = doc.createElement("button");
				button.type = "button";
				button.className = "btn btn-sm";
				button.textContent = "Reload";
				button.addEventListener("click", () => {
					const loc =
						deps.location ||
						win?.location ||
						(typeof location !== "undefined" ? location : null);
					loc?.reload?.();
				});
				errorEl.appendChild(button);
			}
		} else {
			errorEl.textContent = message;
		}
		errorEl.hidden = false;
		if (errorWrap) {
			errorWrap.hidden = false;
		}
	};

	const loadThree = async () => {
		if (threeModules) {
			return threeModules;
		}
		const importer =
			deps.importModule || ((specifier) => import(specifier));
		const [three, stl, orbit] = await Promise.all([
			importer("./three.module.min.js"),
			importer("./STLLoader.js"),
			importer("./OrbitControls.js"),
		]);
		threeModules = {
			THREE: three,
			STLLoader: stl.STLLoader,
			OrbitControls: orbit.OrbitControls,
		};
		return threeModules;
	};

	const fetchBytes = async (url, signal) => {
		const fetchImpl = deps.fetch || globalThis.fetch;
		if (typeof fetchImpl !== "function") {
			throw viewerError("fetch", "fetch unavailable");
		}
		let response;
		try {
			response = await fetchImpl(url, {
				method: "GET",
				signal,
				credentials: "same-origin",
				redirect: "follow",
				headers: { Accept: "model/stl, application/octet-stream" },
			});
		} catch (err) {
			if (err && err.name === "AbortError") {
				throw err;
			}
			throw viewerError("fetch", "fetch failed", err);
		}
		if (response.status === 404) {
			throw viewerError("stale", "asset version outdated");
		}
		if (response.status === 401 || response.status === 403) {
			throw viewerError("signin", "sign-in required");
		}
		if (response.redirected && /\/auth\/login|\/login|\/signin/i.test(response.url || "")) {
			throw viewerError("signin", "redirected to sign-in");
		}
		if (!response.ok) {
			throw viewerError("fetch", `unexpected status ${response.status}`);
		}
		const contentType = String(
			response.headers?.get?.("content-type") || "",
		).toLowerCase();
		if (contentType && !/stl|octet-stream/.test(contentType)) {
			if (/text\/html/.test(contentType)) {
				throw viewerError("signin", "sign-in page returned");
			}
			throw viewerError("nonstl", `unexpected content type ${contentType}`);
		}
		try {
			return await response.arrayBuffer();
		} catch (err) {
			if (err && err.name === "AbortError") {
				throw err;
			}
			throw viewerError("fetch", "response body failed", err);
		}
	};

	const ensureRenderer = async () => {
		if (renderer) {
			return renderer;
		}
		if (deps.renderer) {
			renderer =
				typeof deps.renderer === "function"
					? await deps.renderer({
							container: canvasHost,
							element,
							document: doc,
							window: win,
							THREE: threeModules?.THREE,
							OrbitControls: threeModules?.OrbitControls,
						})
					: deps.renderer;
			return renderer;
		}
		const modules = threeModules || (await loadThree());
		threeModules = modules;
		renderer = createDefaultRenderer({
			container: canvasHost,
			doc,
			win,
			THREE: modules.THREE,
			OrbitControls: modules.OrbitControls,
			onContextLost: () => {
				if (disposed) {
					return;
				}
				renderer?.clearGeometry?.();
				showError(MESSAGES.contextLost);
			},
		});
		return renderer;
	};

	const classifyError = (err) => {
		const kind = err?.viewerKind;
		if (kind === "stale") {
			return { message: STALE_MESSAGE, reload: true };
		}
		if (kind && MESSAGES[kind]) {
			return { message: MESSAGES[kind] };
		}
		return { message: MESSAGES.unknown };
	};

	const load = async (urlOrBytes) => {
		if (disposed) {
			return;
		}
		generation += 1;
		const myGeneration = generation;
		if (controller) {
			controller.abort();
		}
		controller = typeof AbortController === "function" ? new AbortController() : null;
		const signal = controller?.signal;

		showLoading();
		pendingRendererClear();

		const current = () =>
			!disposed && myGeneration === generation;

		try {
			let bytes;
			if (isBytes(urlOrBytes)) {
				bytes = toArrayBuffer(urlOrBytes);
			} else if (typeof urlOrBytes === "string" && urlOrBytes) {
				bytes = await fetchBytes(urlOrBytes, signal);
				if (!current()) {
					return;
				}
			} else {
				throw viewerError("parse", "load needs a URL or STL bytes");
			}

			let geometry;
			if (deps.parseSTL) {
				try {
					geometry = await deps.parseSTL(bytes);
				} catch (err) {
					throw viewerError("parse", "parse failed", err);
				}
				if (!current()) {
					return;
				}
			} else {
				try {
					await loadThree();
				} catch (err) {
					if (!current()) {
						return;
					}
					throw viewerError("module", "three module load failed", err);
				}
				if (!current()) {
					return;
				}
				try {
					const loader = new threeModules.STLLoader();
					geometry = loader.parse(bytes);
				} catch (err) {
					throw viewerError("parse", "parse failed", err);
				}
				if (!current()) {
					return;
				}
			}

			const size = measureGeometry(geometry, threeModules?.THREE);

			let activeRenderer;
			try {
				activeRenderer = await ensureRenderer();
			} catch (err) {
				if (!current()) {
					return;
				}
				throw err;
			}
			if (disposed) {
				activeRenderer?.dispose?.();
				return;
			}
			if (!current()) {
				return;
			}
			activeRenderer.setGeometry?.(geometry);
			showReady(size);
		} catch (err) {
			if (disposed || !current()) {
				return;
			}
			if (err && err.name === "AbortError") {
				return;
			}
			renderer?.clearGeometry?.();
			const failure = classifyError(err);
			showError(failure.message, { reload: failure.reload });
		}
	};

	function pendingRendererClear() {
		if (renderer && typeof renderer.clearGeometry === "function") {
			renderer.clearGeometry();
		} else if (renderer && typeof renderer.setGeometry === "function") {
			renderer.setGeometry(null);
		}
		if (sizeEl) {
			sizeEl.hidden = true;
		}
		if (resetBtn) {
			resetBtn.hidden = true;
		}
		if (resetWrap) {
			resetWrap.hidden = true;
		}
	}

	const resetView = () => {
		if (disposed) {
			return;
		}
		renderer?.resetView?.();
	};

	if (resetBtn && typeof resetBtn.addEventListener === "function") {
		resetHandler = () => resetView();
		resetBtn.addEventListener("click", resetHandler);
	}

	const dispose = () => {
		if (disposed) {
			return;
		}
		disposed = true;
		generation += 1;
		controller?.abort?.();
		controller = null;
		if (resetBtn && resetHandler && typeof resetBtn.removeEventListener === "function") {
			resetBtn.removeEventListener("click", resetHandler);
		}
		resetHandler = null;
		renderer?.dispose?.();
		renderer = null;
		threeModules = null;
	};

	return { load, resetView, dispose };
}

let activeViewer = null;

// mountedViewer returns the viewer booted on the model detail page, if any.
export function mountedViewer() {
	return activeViewer;
}

function bootModelViewer() {
	if (typeof document === "undefined") {
		return null;
	}
	const mount = document.getElementById("model-viewer");
	if (!mount) {
		return null;
	}
	const viewer = mountViewer(mount);
	const url =
		mount.getAttribute("data-stl-url") ||
		mount.dataset?.stlUrl ||
		"";
	if (url) {
		viewer.load(url).catch(() => {});
	}
	return viewer;
}

if (typeof document !== "undefined" && typeof window !== "undefined") {
	activeViewer = bootModelViewer();
	window.addEventListener("pagehide", () => {
		if (activeViewer) {
			activeViewer.dispose();
			activeViewer = null;
		}
	});
	window.addEventListener("pageshow", (event) => {
		if (event.persisted && !activeViewer) {
			activeViewer = bootModelViewer();
		}
	});
}
