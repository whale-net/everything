// Headless-Chrome repro for the interactive 3D viewer. Serves page.html, the
// viewer module and the vendored three.js modules, swaps in fake STL responses
// per scenario, and drives the page over the DevTools protocol.
// Run through run_repro.sh.
//
// Skeleton created in the Scaffold phase; scenario driving lands with the
// viewer implementation.
//
// Usage: node harness.mjs <scenario>
//   normal               default model loads, shows its size in mm, and
//                        orbit/zoom/pan/reset work in light and dark themes.
//   no-webgl             WebGL unavailable: plain language inline error,
//                        download link still works.
//   module-load-fail     model_viewer.js or a three.js module fails to load:
//                        the fallback message shows and download still works.
//   stale-version        an outdated asset version 404s: "LeafLab was updated"
//                        with a Reload button.
//   switch-while-loading selecting another model while loading drops the
//                        earlier result from both preview and download.
//   phone-width          layout at phone width, canvas resizes and leaves room
//                        to scroll the page.

const SCENARIOS = [
	"normal",
	"no-webgl",
	"module-load-fail",
	"stale-version",
	"switch-while-loading",
	"phone-width",
];

const scenario = process.argv[2];
if (!SCENARIOS.includes(scenario)) {
	console.error(`scenario must be one of ${SCENARIOS.join(", ")}`);
	process.exit(2);
}

const required = [
	"MODEL_VIEWER_REPRO_HARNESS",
	"MODEL_VIEWER_JS",
	"THREE_MODULE_JS",
	"THREE_CORE_JS",
	"STL_LOADER_JS",
	"ORBIT_CONTROLS_JS",
];
for (const name of required) {
	if (!process.env[name]) {
		console.error(`environment variable ${name} must be set`);
		process.exit(2);
	}
}

console.error(`repro scenario ${scenario}: harness skeleton, not yet driving the page`);
process.exit(2);
