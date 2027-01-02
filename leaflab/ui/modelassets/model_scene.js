// Shared look for LeafLab 3D previews: the detail page viewer and the list
// page thumbnails light, colour, outline and frame a model the same way.

// A mid-tone part colour stays readable on both light and dark themes.
const MODEL_COLOR = 0x5fb894;
const EDGE_COLOR = 0x0f2a20;
const EDGE_ANGLE_DEGREES = 25;
const FRAME_MARGIN = 1.12;
const VIEW_DIRECTION = [1, -1.15, 0.9];
const GRID_STEP_MM = 10;

// createStage adds neutral lights to scene and returns the part's materials.
// The key light rides on the camera so the side in view is always lit.
export function createStage({ THREE, scene, camera }) {
	const ambient = new THREE.HemisphereLight(0xffffff, 0xb8c0cc, 1.7);
	const key = new THREE.DirectionalLight(0xffffff, 1.9);
	key.position.set(-0.6, 0.9, 1);
	key.target.position.set(0, 0, -1);
	camera.add(key);
	camera.add(key.target);
	ambient.position.set(0, 0, 1);
	scene.add(ambient);
	scene.add(camera);

	const surface = new THREE.MeshStandardMaterial({
		color: MODEL_COLOR,
		roughness: 0.75,
		metalness: 0,
		side: THREE.DoubleSide,
		// Push faces back so outlines on the same plane stay crisp.
		polygonOffset: true,
		polygonOffsetFactor: 1,
		polygonOffsetUnits: 1,
	});
	const outline = new THREE.LineBasicMaterial({
		color: EDGE_COLOR,
		transparent: true,
		opacity: 0.55,
	});

	return {
		surface,
		outline,
		dispose() {
			key.dispose?.();
			ambient.dispose?.();
			surface.dispose?.();
			outline.dispose?.();
		},
	};
}

// createPart returns the shaded mesh plus its outline as one object. dispose
// frees the outline only; the caller owns geometry.
export function createPart({ THREE, geometry, stage }) {
	const edges = new THREE.EdgesGeometry(geometry, EDGE_ANGLE_DEGREES);
	const object = new THREE.Group();
	object.add(new THREE.Mesh(geometry, stage.surface));
	object.add(new THREE.LineSegments(edges, stage.outline));
	return {
		object,
		dispose() {
			edges.dispose?.();
		},
	};
}

// createGrid returns a 10 mm grid under box, like a printer's build plate.
export function createGrid({ THREE, box, color }) {
	const width = box.max.x - box.min.x;
	const depth = box.max.y - box.min.y;
	const cells = Math.ceil((Math.max(width, depth) * 1.3) / GRID_STEP_MM / 2) * 2;
	const grid = new THREE.GridHelper(cells * GRID_STEP_MM, cells, color, color);
	// GridHelper lies in XZ; STL models are Z-up.
	grid.rotation.x = Math.PI / 2;
	grid.position.set(
		(box.min.x + box.max.x) / 2,
		(box.min.y + box.max.y) / 2,
		box.min.z - 0.05,
	);
	grid.material.transparent = true;
	grid.material.opacity = 0.25;
	return grid;
}

// framePart returns the camera placement that just fits geometry in view.
export function framePart({ THREE, geometry, camera }) {
	const box = geometry.boundingBox;
	const center = new THREE.Vector3(
		(box.min.x + box.max.x) / 2,
		(box.min.y + box.max.y) / 2,
		(box.min.z + box.max.z) / 2,
	);
	const length = Math.hypot(...VIEW_DIRECTION);
	const [fx, fy, fz] = VIEW_DIRECTION.map((n) => n / length);
	// Screen axes for a Z-up camera looking back along the view direction.
	const flat = Math.hypot(fx, fy);
	const right = [-fy / flat, fx / flat, 0];
	const up = [-fz * right[1], fz * right[0], fx * right[1] - fy * right[0]];

	const tanHeight = Math.tan((camera.fov / 2) * (Math.PI / 180));
	const tanWidth = tanHeight * (camera.aspect || 1);
	let distance = 1;
	const fit = (x, y, z) => {
		const dx = x - center.x;
		const dy = y - center.y;
		const dz = z - center.z;
		const toward = dx * fx + dy * fy + dz * fz;
		const across = Math.abs(dx * right[0] + dy * right[1]);
		const above = Math.abs(dx * up[0] + dy * up[1] + dz * up[2]);
		distance = Math.max(distance, toward + across / tanWidth, toward + above / tanHeight);
	};
	const points = geometry.attributes?.position?.array;
	if (points?.length) {
		for (let i = 0; i + 2 < points.length; i += 3) {
			fit(points[i], points[i + 1], points[i + 2]);
		}
	} else {
		for (const x of [box.min.x, box.max.x]) {
			for (const y of [box.min.y, box.max.y]) {
				fit(x, y, box.min.z);
				fit(x, y, box.max.z);
			}
		}
	}
	distance *= FRAME_MARGIN;
	const radius = Math.max(
		1,
		Math.hypot(box.max.x - center.x, box.max.y - center.y, box.max.z - center.z),
	);
	return {
		center,
		radius,
		distance,
		position: new THREE.Vector3(
			center.x + fx * distance,
			center.y + fy * distance,
			center.z + fz * distance,
		),
	};
}
