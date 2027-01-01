// SPDX-License-Identifier: GPL-3.0-or-later
//
// Browser customizer for LeafLab models: validates parameter controls, drives
// the render worker and viewer, and updates the download link.

export const SPDX_LICENSE = "GPL-3.0-or-later";

// validateValue checks raw control text against a parameter definition.
// Returns { ok: true, value } or { ok: false, error }.
export function validateValue(raw, parameter) {
	return { ok: false, error: "" };
}

// customFileName returns leaflab-<id> plus one _<name>-<value> suffix for each
// non-default parameter in declared order.
export function customFileName(modelId, parameters, values) {
	return `leaflab-${modelId}.stl`;
}

// mountCustomizer wires the controls, renderer and viewer on the detail page.
// Returns { dispose() }.
export function mountCustomizer(deps) {
	return { dispose() {} };
}
