// Renders a printable .scad file at each parameter sample and checks the mesh:
// the number of separate solids, and that the lowest point sits on the bed.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const BED_TOLERANCE_MM = 0.01;

// Returns { solids, minZ } for an ASCII STL. Facets sharing a vertex belong to
// one solid; a sealed internal void counts as its own solid.
export function analyzeStl(text) {
	const parent = [];
	const ids = new Map();
	let minZ = Infinity;
	const find = (x) => {
		while (parent[x] !== x) {
			parent[x] = parent[parent[x]];
			x = parent[x];
		}
		return x;
	};
	let corner = 0;
	let first = 0;
	for (const m of text.matchAll(/vertex\s+(\S+)\s+(\S+)\s+(\S+)/g)) {
		const key = `${m[1]} ${m[2]} ${m[3]}`;
		let id = ids.get(key);
		if (id === undefined) {
			id = parent.length;
			parent.push(id);
			ids.set(key, id);
			minZ = Math.min(minZ, Number(m[3]));
		}
		if (corner % 3 === 0) first = id;
		else parent[find(id)] = find(first);
		corner += 1;
	}
	return { solids: parent.filter((p, i) => p === i).length, minZ };
}

// Returns a list of problems; empty when the mesh is as expected.
export function meshProblems({ solids, minZ }, { expectSolids, onBed }) {
	if (solids === 0) return ["rendered no geometry"];
	const problems = [];
	if (solids < expectSolids) {
		problems.push(`${solids} solids, expected ${expectSolids}: separate parts have merged`);
	} else if (solids > expectSolids) {
		problems.push(`${solids} solids, expected ${expectSolids}: a piece is loose or a void is sealed in`);
	}
	if (onBed && Math.abs(minZ) > BED_TOLERANCE_MM) {
		problems.push(`lowest point is z=${minZ}, expected 0: the part does not sit flat on the bed`);
	}
	return problems;
}

function main([openscadJs, scadFile, configJson]) {
	const config = JSON.parse(configJson);
	const work = fs.mkdtempSync(path.join(process.env.TEST_TMPDIR ?? os.tmpdir(), "mesh-check-"));
	const out = path.join(work, "part.stl");
	let failures = 0;
	for (const sample of config.cases) {
		const label = sample.join(" ") || "default";
		fs.rmSync(out, { force: true });
		let problems;
		try {
			execFileSync(
				process.execPath,
				[openscadJs, "--export-format=stl", ...sample.flatMap((kv) => ["-D", kv]), "-o", out, scadFile],
				{ stdio: "pipe" },
			);
			problems = meshProblems(analyzeStl(fs.readFileSync(out, "utf8")), config);
		} catch (err) {
			problems = [`OpenSCAD failed: ${err.stderr ?? ""}${err.message}`];
		}
		if (problems.length === 0) console.log(`ok [${label}]`);
		for (const problem of problems) console.error(`FAIL [${label}]: ${problem}`);
		failures += problems.length;
	}
	fs.rmSync(work, { recursive: true, force: true });
	if (failures > 0) process.exitCode = 1;
}

if (process.argv[2] === "--run") main(process.argv.slice(3));
