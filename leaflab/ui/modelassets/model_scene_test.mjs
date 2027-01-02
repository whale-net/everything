// Runs the shared preview scene against the real three.js build.
import assert from "node:assert/strict";
import * as THREE from "./three.module.min.js";
import { createGrid, createPart, createStage, framePart } from "./model_scene.js";

function boxGeometry(x, y, z) {
	const geometry = new THREE.BoxGeometry(x, y, z);
	geometry.translate(x, y * 2, z / 2);
	geometry.computeBoundingBox();
	return geometry;
}

for (const [name, dims, aspect] of [
	["tall", [20, 20, 200], 4 / 3],
	["flat", [200, 120, 3], 4 / 3],
	["phone", [160, 140, 100], 0.9],
]) {
	const geometry = boxGeometry(...dims);
	const camera = new THREE.PerspectiveCamera(45, aspect, 0.1, 5000);
	camera.up.set(0, 0, 1);
	const frame = framePart({ THREE, geometry, camera });
	camera.position.copy(frame.position);
	camera.lookAt(frame.center);
	camera.updateMatrixWorld();
	const points = geometry.attributes.position;
	let extent = 0;
	for (let i = 0; i < points.count; i += 1) {
		const p = new THREE.Vector3().fromBufferAttribute(points, i).project(camera);
		extent = Math.max(extent, Math.abs(p.x), Math.abs(p.y));
	}
	assert.ok(extent < 1, `${name}: part is inside the view (${extent})`);
	assert.ok(extent > 0.8, `${name}: part fills the view (${extent})`);
}

const scene = new THREE.Scene();
const camera = new THREE.PerspectiveCamera(45, 1, 0.1, 2000);
const stage = createStage({ THREE, scene, camera });
const key = camera.children.find((child) => child.isDirectionalLight);
assert.ok(key, "the key light follows the camera");
assert.equal(key.color.getHex(), 0xffffff, "the key light is neutral in every theme");
const hsl = {};
stage.surface.color.getHSL(hsl, THREE.SRGBColorSpace);
assert.ok(hsl.l > 0.45 && hsl.l < 0.75, `the part colour is a mid-tone (${hsl.l})`);

const geometry = boxGeometry(42, 30, 12);
const part = createPart({ THREE, geometry, stage });
const outline = part.object.children.find((child) => child.isLineSegments);
assert.equal(outline.geometry.attributes.position.count, 24, "a box has 12 outlined edges");

const grid = createGrid({ THREE, box: geometry.boundingBox, color: 0x888888 });
grid.updateMatrixWorld();
const gridBox = new THREE.Box3().setFromObject(grid);
assert.ok(gridBox.max.z <= geometry.boundingBox.min.z, "the grid sits under the part");
assert.equal(Math.round(gridBox.max.x - gridBox.min.x) % 10, 0, "the grid is whole 10 mm squares");

console.log("model_scene_test: ok");
