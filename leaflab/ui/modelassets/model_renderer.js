// SPDX-License-Identifier: GPL-3.0-or-later
//
// Main-thread renderer for LeafLab models: holds at most one live render
// worker, drops stale results, and reports state to the page.

const SPDX_LICENSE = "GPL-3.0-or-later";

// createRenderer returns { render(values), cancel(), dispose() } and reports
// state via onState({ state, values, stl?, error? }).
export function createRenderer({ modelId, assetBase, onState, workerFactory } = {}) {
	void modelId;
	void assetBase;
	void workerFactory;
	return {
		render(values) {
			if (typeof onState === "function") {
				onState({
					state: "failed",
					values,
					error: { kind: "script", message: "renderer not implemented" },
				});
			}
		},
		cancel() {},
		dispose() {},
	};
}
