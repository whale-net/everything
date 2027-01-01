// SPDX-License-Identifier: GPL-3.0-or-later
//
// Module web worker that renders one LeafLab model with the OpenSCAD web
// build. Each request gets a fresh engine instance and returns STL bytes as a
// transferable. See model_renderer.js for the main-thread side.

const SPDX_LICENSE = "GPL-3.0-or-later";

// Placeholder render entry point; the Implementation phase fills this in.
export function handleRenderRequest(message) {
	return {
		ok: false,
		error: { kind: "script", message: "render worker not implemented" },
	};
}

if (typeof self !== "undefined" && typeof self.postMessage === "function") {
	self.onmessage = (event) => {
		self.postMessage(handleRenderRequest(event.data));
	};
}
