// First-party interactive 3D viewer for the LeafLab model detail page.
//
// Skeleton created in the Scaffold phase: the exported interface is fixed,
// the three.js renderer is injectable for Node tests, and heavy three.js
// modules are loaded with dynamic import in the Implementation phase so a
// module failure leaves the server-rendered download link usable.

// mountViewer mounts a viewer on element and returns its controls.
// deps is optional and carries test/reuse overrides (for example renderer).
export function mountViewer(element, deps = {}) {
	if (!element) {
		throw new Error("mountViewer: element is required");
	}
	void deps;
	return {
		async load(_urlOrBytes) {},
		resetView() {},
		dispose() {},
	};
}
