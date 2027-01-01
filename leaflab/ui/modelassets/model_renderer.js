// SPDX-License-Identifier: GPL-3.0-or-later
//
// Main-thread renderer for LeafLab models: holds at most one live render
// worker, drops stale results, and reports state to the page.

export const SPDX_LICENSE = "GPL-3.0-or-later";

const ERROR_KINDS = new Set(["download", "outdated", "memory", "script"]);
const DEFAULT_ERROR_MESSAGE = "The model could not be rendered.";

function normalizeError(error) {
	const kind = error && ERROR_KINDS.has(error.kind) ? error.kind : "script";
	const message = error && typeof error.message === "string" && error.message.length > 0 ? error.message : DEFAULT_ERROR_MESSAGE;
	return { kind, message };
}

function defaultWorkerFactory(url) {
	return new Worker(url, { type: "module" });
}

// createRenderer returns { render(values), cancel(), dispose() } and reports
// state via onState({ state, values, stl?, error? }).
export function createRenderer({ modelId, assetBase, onState, workerFactory } = {}) {
	const emit = (update) => {
		if (typeof onState === "function") {
			onState(update);
		}
	};

	const makeWorker = typeof workerFactory === "function" ? workerFactory : defaultWorkerFactory;
	let active = null;
	let generation = 0;
	let lastValues = {};
	let disposed = false;

	const workerURL = () => {
		const base = typeof assetBase === "string" && assetBase.length > 0 ? assetBase : "./";
		const href = typeof location !== "undefined" && typeof location.href === "string" ? location.href : "http://localhost/";
		return new URL("openscad_worker.js", new URL(base, href)).href;
	};

	const stopWorker = () => {
		if (!active) {
			return;
		}
		const { worker } = active;
		active = null;
		try {
			worker.onmessage = null;
			worker.onerror = null;
			worker.onmessageerror = null;
			worker.terminate();
		} catch (_) {
			// Worker already gone.
		}
	};

	const fail = (request, error) => {
		if (!active || active.generation !== request.generation) {
			return;
		}
		stopWorker();
		emit({ state: "failed", values: request.values, error: normalizeError(error) });
	};

	const finish = (request, stl) => {
		if (!active || active.generation !== request.generation) {
			return;
		}
		stopWorker();
		emit({ state: "ready", values: request.values, stl });
	};

	const classifyCrash = (event) => {
		const text = `${event?.message ?? ""} ${event?.error?.message ?? ""}`;
		if (/out of memory|OOM|cannot enlarge memory|rangeerror|abort/i.test(text)) {
			return { kind: "memory", message: "The render ran out of memory." };
		}
		return { kind: "script", message: DEFAULT_ERROR_MESSAGE };
	};

	const render = (values) => {
		if (disposed) {
			throw new Error("renderer disposed");
		}
		stopWorker();
		generation += 1;
		const request = {
			generation,
			values: values && typeof values === "object" ? values : {},
		};
		lastValues = request.values;

		let worker;
		try {
			worker = makeWorker(workerURL());
		} catch (error) {
			emit({ state: "failed", values: request.values, error: normalizeError({ kind: "download", message: String(error?.message ?? error) }) });
			return;
		}

		active = { worker, generation: request.generation, values: request.values };
		emit({ state: "working", values: request.values });

		worker.onmessage = (event) => {
			const message = event?.data ?? {};
			if (!active || active.generation !== request.generation || message.generation !== request.generation) {
				return;
			}
			if (!message.ok) {
				fail(request, message.error);
				return;
			}
			if (!message.stl) {
				fail(request, { kind: "script", message: DEFAULT_ERROR_MESSAGE });
				return;
			}
			finish(request, message.stl);
		};
		worker.onerror = (event) => {
			fail(request, classifyCrash(event));
		};
		worker.onmessageerror = () => {
			fail(request, { kind: "script", message: DEFAULT_ERROR_MESSAGE });
		};

		try {
			worker.postMessage({
				type: "render",
				generation: request.generation,
				modelId,
				assetBase,
				values: request.values,
			});
		} catch (error) {
			fail(request, { kind: "script", message: String(error?.message ?? error) });
		}
	};

	const cancel = () => {
		if (disposed) {
			return;
		}
		generation += 1;
		stopWorker();
		emit({ state: "cancelled", values: lastValues });
	};

	const dispose = () => {
		if (disposed) {
			return;
		}
		disposed = true;
		generation += 1;
		stopWorker();
	};

	return { render, cancel, dispose };
}
