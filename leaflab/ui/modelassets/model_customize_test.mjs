// Node tests for model_customize.js. The implementation lands in Testing.
import assert from "node:assert/strict";
import { validateValue, customFileName, mountCustomizer } from "./model_customize.js";

const tests = [];
const test = (name, fn) => tests.push([name, fn]);

const parameter = {
	Name: "board_l",
	Label: "Perfboard length",
	Measure: "Along the long edge.",
	Unit: "mm",
	Default: 80,
	Min: 73.5,
	Max: 100,
	Step: 0.5,
	Mates: [],
};

test("exports the customizer interface", () => {
	assert.equal(typeof validateValue, "function");
	assert.equal(typeof customFileName, "function");
	assert.equal(typeof mountCustomizer, "function");
	assert.equal(typeof mountCustomizer({}).dispose, "function");
});

test("default file name", () => {
	assert.equal(customFileName("mux_box", [parameter], { board_l: 80 }), "leaflab-mux_box.stl");
});

let failed = 0;
for (const [name, fn] of tests) {
	try {
		await fn();
	} catch (error) {
		failed += 1;
		console.error(`FAIL ${name}: ${error?.message ?? error}`);
	}
}
if (failed > 0) {
	process.exit(1);
}
console.log(`model_customize: ${tests.length} passed`);
