// SPDX-License-Identifier: GPL-3.0-or-later
//
// Browser customizer for LeafLab models: validates parameter controls, drives
// the render worker and viewer, and updates the download link.

export const SPDX_LICENSE = "GPL-3.0-or-later";

const EPSILON = 1e-6;
const NUMBER_TEXT = /^-?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/;
const DEFAULT_DEBOUNCE_MS = 250;

const FAILURE_MESSAGES = {
	download:
		"The render engine could not be downloaded. Check your connection, then retry.",
	memory:
		"The render ran out of memory. Try a smaller change or close other tabs.",
	script:
		"The model script could not be rendered for these values. Adjust the values or reset them.",
	outdated:
		"LeafLab was updated. Reload the page to render with the current model.",
};

function formatNumber(value) {
	if (!Number.isFinite(value)) {
		return "";
	}
	if (Object.is(value, -0)) {
		return "0";
	}
	return String(value);
}

function pickNumber(source, ...names) {
	if (!source || typeof source !== "object") {
		return NaN;
	}
	for (const name of names) {
		if (source[name] !== undefined && source[name] !== null && source[name] !== "") {
			const value = Number(source[name]);
			if (Number.isFinite(value)) {
				return value;
			}
		}
	}
	return NaN;
}

function pickText(source, ...names) {
	if (!source || typeof source !== "object") {
		return "";
	}
	for (const name of names) {
		if (source[name] !== undefined && source[name] !== null) {
			return String(source[name]);
		}
	}
	return "";
}

function normalizeMates(source) {
	if (!source || typeof source !== "object") {
		return [];
	}
	const raw = source.Mates ?? source.mates;
	if (Array.isArray(raw)) {
		return raw.map((mate) => String(mate).trim()).filter(Boolean);
	}
	if (typeof raw === "string") {
		return raw
			.split(",")
			.map((mate) => mate.trim())
			.filter(Boolean);
	}
	return [];
}

function normalizeParameter(parameter) {
	const name = pickText(parameter, "Name", "name");
	const defaultValue = pickNumber(parameter, "Default", "default", "defaultValue");
	return {
		Name: name,
		name,
		Label: pickText(parameter, "Label", "label"),
		Measure: pickText(parameter, "Measure", "measure"),
		Unit: pickText(parameter, "Unit", "unit"),
		Default: defaultValue,
		defaultValue,
		Min: pickNumber(parameter, "Min", "min"),
		Max: pickNumber(parameter, "Max", "max"),
		Step: pickNumber(parameter, "Step", "step"),
		Mates: normalizeMates(parameter),
	};
}

function rangeMessage(parameter, includeStep) {
	const min = parameter.Min;
	const max = parameter.Max;
	const unit = parameter.Unit ? ` ${parameter.Unit}` : "";
	let message;
	if (Number.isFinite(min) && Number.isFinite(max)) {
		message = `Enter a number from ${formatNumber(min)} to ${formatNumber(max)}${unit}`;
	} else {
		message = "Enter a number";
	}
	if (includeStep && Number.isFinite(parameter.Step) && parameter.Step > 0) {
		message += ` in steps of ${formatNumber(parameter.Step)}`;
	}
	return message + ".";
}

// validateValue checks raw control text against a parameter definition.
// Returns { ok: true, value } or { ok: false, error }.
export function validateValue(raw, parameter) {
	const p = normalizeParameter(parameter);
	const allowed = rangeMessage(p, false);
	if (raw === null || raw === undefined) {
		return { ok: false, error: allowed };
	}
	const text = String(raw).trim();
	if (text.length === 0 || !NUMBER_TEXT.test(text)) {
		return { ok: false, error: allowed };
	}
	const value = Number(text);
	if (!Number.isFinite(value)) {
		return { ok: false, error: allowed };
	}
	if (Number.isFinite(p.Min) && value < p.Min - EPSILON) {
		return { ok: false, error: rangeMessage(p, false) };
	}
	if (Number.isFinite(p.Max) && value > p.Max + EPSILON) {
		return { ok: false, error: rangeMessage(p, false) };
	}
	if (Number.isFinite(p.Step) && p.Step > 0 && Number.isFinite(p.Min)) {
		const steps = (value - p.Min) / p.Step;
		if (Math.abs(steps - Math.round(steps)) > EPSILON) {
			return { ok: false, error: rangeMessage(p, true) };
		}
	}
	return { ok: true, value };
}

// customFileName returns leaflab-<id> plus one _<name>-<value> suffix for each
// non-default parameter in declared order.
export function customFileName(modelId, parameters, values) {
	const list = Array.isArray(parameters) ? parameters : [];
	const supplied = values && typeof values === "object" ? values : {};
	let name = `leaflab-${modelId}`;
	for (const rawParameter of list) {
		const parameter = normalizeParameter(rawParameter);
		if (!parameter.name) {
			continue;
		}
		const rawValue = supplied[parameter.name];
		if (rawValue === undefined || rawValue === null || rawValue === "") {
			continue;
		}
		const value = typeof rawValue === "number" ? rawValue : Number(rawValue);
		if (!Number.isFinite(value)) {
			continue;
		}
		if (Number.isFinite(parameter.defaultValue) && Math.abs(value - parameter.defaultValue) <= EPSILON) {
			continue;
		}
		name += `_${parameter.name}-${formatNumber(value)}`;
	}
	return `${name}.stl`;
}

function attr(element, name) {
	if (!element || typeof element.getAttribute !== "function") {
		return null;
	}
	try {
		return element.getAttribute(name);
	} catch (_) {
		return null;
	}
}

function findBlock(root, name) {
	if (!root || typeof root.querySelector !== "function") {
		return null;
	}
	try {
		return root.querySelector(`[data-parameter="${name}"]`);
	} catch (_) {
		return null;
	}
}

function readDomParameters(doc, root) {
	if (!root || typeof root.querySelectorAll !== "function") {
		return [];
	}
	let blocks;
	try {
		blocks = Array.from(root.querySelectorAll("[data-parameter]"));
	} catch (_) {
		return [];
	}
	const definitions = [];
	for (const block of blocks) {
		const name = attr(block, "data-parameter") || "";
		if (!name) {
			continue;
		}
		const input =
			(typeof block.querySelector === "function" ? block.querySelector("input") : null) ||
			doc?.getElementById?.(`param-${name}`) ||
			null;
		const defaultValue = parseFloat(attr(input, "data-default") ?? attr(input, "value") ?? "");
		const labelEl = typeof block.querySelector === "function" ? block.querySelector("label") : null;
		definitions.push({
			Name: name,
			Label: labelEl?.textContent?.trim?.() ?? "",
			Unit: "",
			Default: defaultValue,
			Min: parseFloat(attr(input, "min") ?? ""),
			Max: parseFloat(attr(input, "max") ?? ""),
			Step: parseFloat(attr(input, "step") ?? ""),
			Mates: (attr(block, "data-mates") || "")
				.split(",")
				.map((mate) => mate.trim())
				.filter(Boolean),
		});
	}
	return definitions;
}

function isDefaultValue(value, definition) {
	if (!Number.isFinite(definition.defaultValue)) {
		return false;
	}
	return Math.abs(value - definition.defaultValue) <= EPSILON;
}

function sameValues(a, b) {
	if (!a || !b || typeof a !== "object" || typeof b !== "object") {
		return false;
	}
	const keysA = Object.keys(a);
	const keysB = Object.keys(b);
	if (keysA.length !== keysB.length) {
		return false;
	}
	for (const key of keysA) {
		const left = Number(a[key]);
		const right = Number(b[key]);
		if (!Number.isFinite(left) || !Number.isFinite(right)) {
			if (a[key] !== b[key]) {
				return false;
			}
			continue;
		}
		if (Math.abs(left - right) > EPSILON) {
			return false;
		}
	}
	return true;
}

// mountCustomizer wires the controls, renderer and viewer on the detail page.
// Returns { dispose() }.
export function mountCustomizer(deps = {}) {
	const doc = deps.document || (typeof document !== "undefined" ? document : null);
	const win = deps.window || (typeof window !== "undefined" ? window : null);
	const root = deps.root || null;
	const hasWork = Boolean(root || deps.parameters || deps.controls);
	if (!hasWork) {
		return { dispose() {} };
	}

	const modelId = deps.modelId || attr(root, "data-model-id") || root?.dataset?.modelId || "";
	const assetBase = deps.assetBase || attr(root, "data-asset-base") || "";
	const defaultStlUrl =
		deps.defaultStlUrl ||
		attr(root, "data-default-stl-url") ||
		root?.dataset?.defaultStlUrl ||
		attr(deps.download, "href") ||
		"";

	const definitions = Array.isArray(deps.parameters)
		? deps.parameters
		: readDomParameters(doc, root);

	const items = definitions.map((rawDefinition) => {
		const parameter = normalizeParameter(rawDefinition);
		const block = findBlock(root, parameter.name);
		const input =
			deps.controls?.[parameter.name] ||
			(typeof block?.querySelector === "function" ? block.querySelector("input") : null) ||
			doc?.getElementById?.(`param-${parameter.name}`) ||
			null;
		const error =
			deps.errors?.[parameter.name] ||
			(typeof block?.querySelector === "function" ? block.querySelector("[data-param-error]") : null) ||
			doc?.getElementById?.(`param-${parameter.name}-error`) ||
			null;
		const reset =
			deps.resets?.[parameter.name] ||
			(typeof block?.querySelector === "function" ? block.querySelector("[data-param-reset]") : null) ||
			doc?.querySelector?.(`[data-param-reset="${parameter.name}"]`) ||
			null;
		return { ...parameter, input, error, reset };
	});

	const statusEl = deps.statusEl || doc?.getElementById?.("model-customize-status") || null;
	const download = deps.download || doc?.getElementById?.("model-download") || null;
	const downloadReason =
		deps.downloadReason || doc?.getElementById?.("model-download-reason") || null;
	const downloadMates =
		deps.downloadMates || doc?.getElementById?.("model-download-mates") || null;
	const resetAll = deps.resetAll || doc?.getElementById?.("model-parameters-reset-all") || null;
	const viewerEl = deps.viewerEl || doc?.getElementById?.("model-viewer") || null;
	const defaultFileName =
		attr(download, "download") || `leaflab-${modelId}.stl`;

	const debounceMs = Number.isFinite(deps.debounceMs) ? deps.debounceMs : DEFAULT_DEBOUNCE_MS;
	const setTimer = deps.setTimeout || ((fn, ms) => setTimeout(fn, ms));
	const clearTimer = deps.clearTimeout || ((id) => clearTimeout(id));

	let disposed = false;
	let renderer = null;
	let debounceTimer = null;
	let renderToken = 0;
	let statusState = "idle";
	let activeBlobUrl = null;
	let previewCustomized = false;
	let viewer = deps.viewer || null;
	let viewerPromise = null;
	const listeners = [];

	function addListener(target, type, handler) {
		if (!target || typeof target.addEventListener !== "function") {
			return;
		}
		target.addEventListener(type, handler);
		listeners.push({ target, type, handler });
	}

	function removeListeners() {
		for (const { target, type, handler } of listeners) {
			try {
				target.removeEventListener?.(type, handler);
			} catch (_) {
				// Already detached.
			}
		}
		listeners.length = 0;
	}

	function cancelPending() {
		if (debounceTimer !== null) {
			clearTimer(debounceTimer);
			debounceTimer = null;
		}
	}

	function revokeBlob() {
		if (!activeBlobUrl) {
			return;
		}
		const revoke =
			deps.revokeObjectURL ||
			((url) => globalThis.URL?.revokeObjectURL?.(url));
		try {
			revoke(activeBlobUrl);
		} catch (_) {
			// URL already revoked.
		}
		activeBlobUrl = null;
	}

	function makeBlobUrl(stl) {
		const BlobCtor = deps.Blob || globalThis.Blob;
		const create =
			deps.createObjectURL ||
			((blob) => globalThis.URL?.createObjectURL?.(blob));
		if (typeof BlobCtor !== "function" || typeof create !== "function") {
			return null;
		}
		try {
			return create(new BlobCtor([stl], { type: "model/stl" }));
		} catch (_) {
			return null;
		}
	}

	function setDownloadAvailable(url, filename) {
		if (!download) {
			return;
		}
		download.setAttribute?.("href", url);
		download.setAttribute?.("download", filename);
		download.removeAttribute?.("aria-disabled");
		download.classList?.remove?.("btn-disabled");
		if (downloadReason) {
			downloadReason.textContent = "";
			downloadReason.hidden = true;
		}
	}

	function setDownloadUnavailable(reason) {
		if (download) {
			download.removeAttribute?.("href");
			download.removeAttribute?.("download");
			download.setAttribute?.("aria-disabled", "true");
			download.classList?.add?.("btn-disabled");
		}
		if (downloadReason) {
			downloadReason.textContent = reason;
			downloadReason.hidden = false;
		}
	}

	function updateDownloadMates(values) {
		if (!downloadMates) {
			return;
		}
		const names = [];
		if (values) {
			for (const item of items) {
				const value = values[item.name];
				if (value === undefined || isDefaultValue(value, item)) {
					continue;
				}
				for (const mate of item.Mates) {
					if (!names.includes(mate)) {
						names.push(mate);
					}
				}
			}
		}
		if (names.length === 0) {
			downloadMates.textContent = "";
			downloadMates.hidden = true;
		} else {
			downloadMates.textContent = `Use the same value on: ${names.join(", ")}`;
			downloadMates.hidden = false;
		}
	}

	function applyError(item, message) {
		if (item.error && !attr(item.error, "id")) {
			item.error.setAttribute?.("id", `param-${item.name}-error`);
		}
		if (item.input) {
			if (message) {
				item.input.setAttribute?.("aria-invalid", "true");
				const errorId = attr(item.error, "id");
				if (errorId) {
					item.input.setAttribute?.("aria-describedby", errorId);
				}
			} else {
				item.input.removeAttribute?.("aria-invalid");
				item.input.removeAttribute?.("aria-describedby");
			}
		}
		if (item.error) {
			item.error.textContent = message || "";
			item.error.hidden = !message;
		}
	}

	function rawValueOf(item) {
		if (item.input && typeof item.input.value === "string") {
			return item.input.value;
		}
		return item.rawValue ?? "";
	}

	function setControlValue(item, text) {
		item.rawValue = text;
		if (item.input) {
			item.input.value = text;
		}
	}

	function computeValues() {
		const values = {};
		let valid = true;
		for (const item of items) {
			const result = validateValue(rawValueOf(item), item);
			applyError(item, result.ok ? null : result.error);
			if (!result.ok) {
				valid = false;
				continue;
			}
			values[item.name] = result.value;
		}
		return { valid, values };
	}

	function allAtDefault(values) {
		for (const item of items) {
			const value = values[item.name];
			if (value === undefined || !isDefaultValue(value, item)) {
				return false;
			}
		}
		return true;
	}

	function markPreviewUpdating(on) {
		if (viewerEl) {
			if (on) {
				viewerEl.setAttribute?.("aria-busy", "true");
			} else {
				viewerEl.removeAttribute?.("aria-busy");
			}
		}
		const viewerStatus =
			doc?.getElementById?.("model-viewer-status") ||
			(typeof viewerEl?.querySelector === "function"
				? viewerEl.querySelector("#model-viewer-status")
				: null);
		if (!viewerStatus) {
			return;
		}
		if (on) {
			viewerStatus.textContent = "Updating preview…";
			viewerStatus.hidden = false;
		} else if (viewerStatus.textContent === "Updating preview…") {
			viewerStatus.textContent = "";
			viewerStatus.hidden = true;
		}
	}

	function resolveViewer() {
		if (viewer) {
			return Promise.resolve(viewer);
		}
		if (deps.mountViewer && viewerEl) {
			try {
				viewer = deps.mountViewer(viewerEl);
			} catch (_) {
				viewer = null;
			}
			if (viewer) {
				return Promise.resolve(viewer);
			}
		}
		if (viewerPromise) {
			return viewerPromise;
		}
		viewerPromise = import("./model_viewer.js")
			.then((mod) => {
				const mounted =
					typeof mod.mountedViewer === "function" ? mod.mountedViewer() : null;
				if (mounted) {
					viewer = mounted;
				}
				return viewer;
			})
			.catch(() => null);
		return viewerPromise;
	}

	function loadPreviewSource(source) {
		const apply = (target) => {
			if (!target || typeof target.load !== "function") {
				return;
			}
			try {
				const result = target.load(source);
				if (result && typeof result.catch === "function") {
					result.catch(() => {});
				}
			} catch (_) {
				// Viewer failures never block the customized download.
			}
		};
		if (viewer) {
			apply(viewer);
			return;
		}
		if (viewerPromise) {
			viewerPromise.then(apply);
			return;
		}
		resolveViewer().then(apply);
	}

	function clearStatusElement() {
		if (!statusEl) {
			return;
		}
		if (typeof statusEl.replaceChildren === "function") {
			statusEl.replaceChildren();
		} else if (statusEl.children && typeof statusEl.removeChild === "function") {
			while (statusEl.firstChild) {
				statusEl.removeChild(statusEl.firstChild);
			}
			statusEl.textContent = "";
		} else {
			statusEl.textContent = "";
		}
	}

	function makeButton(label, onClick) {
		const button = doc.createElement("button");
		button.type = "button";
		button.className = "btn btn-ghost btn-sm";
		button.textContent = label;
		addListener(button, "click", (event) => {
			event?.preventDefault?.();
			onClick();
		});
		return button;
	}

	function statusText(update) {
		switch (update.state) {
			case "working":
				return "Rendering…";
			case "ready":
				return "Ready. The preview and download are updated.";
			case "failed":
				return (
					(update.error && update.error.message) ||
					FAILURE_MESSAGES.script
				);
			case "cancelled":
				return "Render cancelled.";
			case "invalid":
				return "Fix the highlighted values to render.";
			case "default":
				return "Showing the default model.";
			default:
				return "";
		}
	}

	function showStatus(update) {
		statusState = update.state;
		if (!statusEl) {
			return;
		}
		clearStatusElement();
		if (!doc || typeof doc.createElement !== "function") {
			statusEl.textContent = statusText(update);
			return;
		}
		const row = doc.createElement("div");
		row.className = "flex flex-wrap items-center gap-2";
		const label = doc.createElement("span");
		label.className = "text-sm";
		label.textContent = statusText(update);
		row.appendChild(label);
		if (update.state === "working") {
			row.appendChild(makeButton("Cancel", cancelRender));
		} else if (update.state === "failed") {
			row.appendChild(makeButton("Retry", startRenderNow));
			row.appendChild(makeButton("Reset", resetAllControls));
			if (update.error?.kind === "outdated") {
				row.appendChild(makeButton("Reload", reloadPage));
			}
		} else if (update.state === "cancelled") {
			row.appendChild(makeButton("Render", startRenderNow));
		}
		statusEl.appendChild(row);
	}

	function reloadPage() {
		const location = deps.location || win?.location || globalThis.location;
		location?.reload?.();
	}

	function restoreDefaults(updatePreview) {
		revokeBlob();
		if (download) {
			setDownloadAvailable(defaultStlUrl, defaultFileName);
		}
		updateDownloadMates(null);
		if (updatePreview && previewCustomized) {
			previewCustomized = false;
			loadPreviewSource(defaultStlUrl);
		} else if (!updatePreview) {
			previewCustomized = false;
		}
		markPreviewUpdating(false);
	}

	function showInvalidState() {
		readyStateResetForInvalid();
		updateDownloadMates(null);
		markPreviewUpdating(false);
		showStatus({ state: "invalid" });
	}

	function readyStateResetForInvalid() {
		revokeBlob();
		setDownloadUnavailable("Download is unavailable while a value is invalid.");
	}

	function handleRenderFailure(error) {
		const kind = error && typeof error.kind === "string" ? error.kind : "script";
		const message = FAILURE_MESSAGES[kind] || FAILURE_MESSAGES.script;
		revokeBlob();
		setDownloadUnavailable("Download is unavailable until a render succeeds.");
		updateDownloadMates(null);
		markPreviewUpdating(false);
		showStatus({ state: "failed", error: { kind, message } });
	}

	function applyReady(stl, values) {
		if (!stl) {
			handleRenderFailure({ kind: "script" });
			return;
		}
		const nextUrl = makeBlobUrl(stl);
		if (!nextUrl) {
			handleRenderFailure({ kind: "script" });
			return;
		}
		revokeBlob();
		activeBlobUrl = nextUrl;
		setDownloadAvailable(nextUrl, customFileName(modelId, items, values));
		updateDownloadMates(values);
		markPreviewUpdating(false);
		previewCustomized = true;
		loadPreviewSource(stl);
		showStatus({ state: "ready" });
	}

	function handleRendererState(update) {
		if (disposed || !update) {
			return;
		}
		const check = computeValues();
		if (!check.valid) {
			showInvalidState();
			return;
		}
		if (allAtDefault(check.values)) {
			return;
		}
		if (update.state === "cancelled") {
			markPreviewUpdating(false);
			setDownloadUnavailable(
				"The render was cancelled. Download is unavailable until you render again.",
			);
			showStatus({ state: "cancelled" });
			return;
		}
		if (!sameValues(update.values, check.values)) {
			return;
		}
		if (update.state === "working") {
			setDownloadUnavailable(
				"Rendering… Download is available when the render finishes.",
			);
			updateDownloadMates(check.values);
			markPreviewUpdating(true);
			showStatus({ state: "working" });
			return;
		}
		if (update.state === "ready") {
			applyReady(update.stl, check.values);
			return;
		}
		if (update.state === "failed") {
			handleRenderFailure(update.error);
		}
	}

	function ensureRenderer() {
		if (renderer) {
			return Promise.resolve(renderer);
		}
		const factory = deps.createRenderer;
		if (typeof factory === "function") {
			renderer = factory({
				modelId,
				assetBase,
				onState: handleRendererState,
				workerFactory: deps.workerFactory,
			});
			return Promise.resolve(renderer);
		}
		return import("./model_renderer.js").then((mod) => {
			renderer = mod.createRenderer({
				modelId,
				assetBase,
				onState: handleRendererState,
				workerFactory: deps.workerFactory,
			});
			return renderer;
		});
	}

	function startRenderNow() {
		cancelPending();
		if (disposed) {
			return;
		}
		const check = computeValues();
		if (!check.valid) {
			showInvalidState();
			return;
		}
		if (allAtDefault(check.values)) {
			restoreDefaults(true);
			showStatus({ state: "default" });
			return;
		}
		const token = ++renderToken;
		setDownloadUnavailable(
			"Rendering… Download is available when the render finishes.",
		);
		updateDownloadMates(check.values);
		markPreviewUpdating(true);
		showStatus({ state: "working" });
		ensureRenderer()
			.then((active) => {
				if (disposed || token !== renderToken) {
					return;
				}
				const again = computeValues();
				if (!again.valid) {
					showInvalidState();
					return;
				}
				if (allAtDefault(again.values)) {
					restoreDefaults(true);
					showStatus({ state: "default" });
					return;
				}
				try {
					active.render(again.values);
				} catch (error) {
					if (disposed || token !== renderToken) {
						return;
					}
					handleRenderFailure({
						kind: "script",
						message: String(error?.message ?? error),
					});
				}
			})
			.catch((error) => {
				if (disposed || token !== renderToken) {
					return;
				}
				handleRenderFailure({
					kind: "download",
					message: String(error?.message ?? error),
				});
			});
	}

	function cancelRender() {
		cancelPending();
		renderToken += 1;
		markPreviewUpdating(false);
		if (renderer) {
			try {
				renderer.cancel();
			} catch (_) {
				// Renderer already stopped.
			}
		}
		setDownloadUnavailable(
			"The render was cancelled. Download is unavailable until you render again.",
		);
		showStatus({ state: "cancelled" });
	}

	function resetAllControls() {
		if (disposed) {
			return;
		}
		for (const item of items) {
			setControlValue(item, formatNumber(item.defaultValue));
			applyError(item, null);
		}
		cancelPending();
		renderToken += 1;
		if (renderer) {
			try {
				renderer.cancel();
			} catch (_) {
				// Renderer already stopped.
			}
		}
		restoreDefaults(true);
		showStatus({ state: "default" });
	}

	function resetOneControl(item) {
		if (disposed) {
			return;
		}
		setControlValue(item, formatNumber(item.defaultValue));
		applyError(item, null);
		handleControlChange();
	}

	function handleControlChange() {
		if (disposed) {
			return;
		}
		const check = computeValues();
		if (!check.valid) {
			cancelPending();
			renderToken += 1;
			if (renderer && statusState === "working") {
				try {
					renderer.cancel();
				} catch (_) {
					// Renderer already stopped.
				}
			}
			showInvalidState();
			return;
		}
		if (allAtDefault(check.values)) {
			cancelPending();
			renderToken += 1;
			if (renderer && statusState === "working") {
				try {
					renderer.cancel();
				} catch (_) {
					// Renderer already stopped.
				}
			}
			restoreDefaults(true);
			showStatus({ state: "default" });
			return;
		}
		updateDownloadMates(check.values);
		setDownloadUnavailable(
			"Rendering… Download is available when the render finishes.",
		);
		markPreviewUpdating(true);
		showStatus({ state: "working" });
		cancelPending();
		debounceTimer = setTimer(() => {
			debounceTimer = null;
			startRenderNow();
		}, debounceMs);
	}

	function onDownloadClick(event) {
		if (attr(download, "aria-disabled") === "true") {
			event?.preventDefault?.();
		}
	}

	for (const item of items) {
		if (item.input) {
			item.input.disabled = false;
			addListener(item.input, "input", () => handleControlChange());
		}
		if (item.reset) {
			item.reset.disabled = false;
			addListener(item.reset, "click", (event) => {
				event?.preventDefault?.();
				resetOneControl(item);
			});
		}
		setControlValue(item, formatNumber(item.defaultValue));
		applyError(item, null);
	}
	if (resetAll) {
		resetAll.disabled = false;
		addListener(resetAll, "click", (event) => {
			event?.preventDefault?.();
			resetAllControls();
		});
	}
	if (download) {
		addListener(download, "click", onDownloadClick);
	}
	setDownloadAvailable(defaultStlUrl, defaultFileName);
	updateDownloadMates(null);
	clearStatusElement();

	return {
		dispose() {
			if (disposed) {
				return;
			}
			disposed = true;
			cancelPending();
			renderToken += 1;
			removeListeners();
			if (renderer) {
				try {
					renderer.dispose();
				} catch (_) {
					// Renderer already disposed.
				}
				renderer = null;
			}
			revokeBlob();
			if (viewer && typeof viewer.dispose === "function") {
				try {
					viewer.dispose();
				} catch (_) {
					// Viewer already disposed.
				}
			}
			viewer = null;
			viewerPromise = null;
			for (const item of items) {
				if (item.input) {
					item.input.disabled = true;
				}
				if (item.reset) {
					item.reset.disabled = true;
				}
			}
			if (resetAll) {
				resetAll.disabled = true;
			}
		},
	};
}

function bootCustomizer() {
	if (typeof document === "undefined") {
		return null;
	}
	const root = document.querySelector("[data-model-customizer]");
	if (!root) {
		return null;
	}
	return mountCustomizer({ root, document });
}

if (typeof document !== "undefined" && typeof window !== "undefined") {
	let activeCustomizer = bootCustomizer();
	window.addEventListener("pagehide", () => {
		if (activeCustomizer) {
			activeCustomizer.dispose();
			activeCustomizer = null;
		}
	});
	window.addEventListener("pageshow", (event) => {
		if (event && event.persisted && !activeCustomizer) {
			activeCustomizer = bootCustomizer();
		}
	});
}
