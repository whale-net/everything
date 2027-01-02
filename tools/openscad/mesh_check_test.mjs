import assert from "node:assert/strict";
import test from "node:test";

import { analyzeStl, meshProblems } from "./mesh_check.mjs";

// ASCII STL of a tetrahedron with its base corner at (x, 0, z).
function tetra(x, z) {
	const p = [[x, 0, z], [x + 1, 0, z], [x, 1, z], [x, 0, z + 1]];
	return [[0, 2, 1], [0, 1, 3], [0, 3, 2], [1, 2, 3]]
		.map((f) => `facet normal 0 0 0\nouter loop\n${f.map((i) => `vertex ${p[i].join(" ")}`).join("\n")}\nendloop\nendfacet`)
		.join("\n");
}

const expected = { expectSolids: 1, onBed: true };

test("one solid on the bed passes", () => {
	assert.deepEqual(meshProblems(analyzeStl(tetra(0, 0)), expected), []);
});

test("a loose piece is reported", () => {
	const mesh = analyzeStl(`${tetra(0, 0)}\n${tetra(5, 0)}`);
	assert.equal(mesh.solids, 2);
	assert.match(meshProblems(mesh, expected)[0], /loose/);
});

test("merged parts are reported", () => {
	assert.match(meshProblems(analyzeStl(tetra(0, 0)), { ...expected, expectSolids: 2 })[0], /merged/);
});

test("geometry below or above the bed is reported", () => {
	for (const z of [-1.55, 2]) {
		assert.match(meshProblems(analyzeStl(tetra(0, z)), expected)[0], /does not sit flat/);
	}
	assert.deepEqual(meshProblems(analyzeStl(tetra(0, -1.55)), { ...expected, onBed: false }), []);
});

test("an empty render is reported", () => {
	assert.deepEqual(meshProblems(analyzeStl("solid x\nendsolid x"), expected), ["rendered no geometry"]);
});
