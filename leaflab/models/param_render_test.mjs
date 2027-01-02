// Parametric render test: render every catalogued model with the pinned
// OpenSCAD engine and packaged scripts, and prove that each declared parameter
// alone, all-min and all-max change the STL geometry.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import crypto from "node:crypto";

const openscadJs = process.env.OPENSCAD_JS;
const scriptsDir = process.env.SCRIPTS_DIR;
const workDir = process.env.WORK_DIR;
if (!openscadJs || !scriptsDir || !workDir) {
  console.error("param_render_test: OPENSCAD_JS, SCRIPTS_DIR and WORK_DIR must be set");
  process.exit(1);
}

// Model -> offered parameters, matching leaflab/models/catalog.go.
const models = {
  smart_pot: { script: "smart_pot/smart_pot.scad", params: ["liner_base_d", "liner_top_d", "liner_h", "mount_count"] },
  pot_sensor_box: { script: "smart_pot/pot_sensor_box.scad", params: ["liner_base_d", "liner_top_d", "liner_h"] },
  pot_sensor_lid: { script: "smart_pot/pot_sensor_lid.scad", params: [] },
  cable_blank: { script: "smart_pot/cable_blank.scad", params: [] },
  power_blank: { script: "smart_pot/power_blank.scad", params: [] },
  mux_box: { script: "breakout_box/mux_box.scad", params: ["mux_board_l", "mux_board_w", "mux_hole_inset"] },
  mux_lid: { script: "breakout_box/mux_lid.scad", params: ["mux_board_l", "mux_board_w"] },
  hub_body: { script: "sensor_hub/hub_body.scad", params: ["mux_board_l", "mux_board_w", "mux_hole_inset"] },
  hub_body_terminal: { script: "sensor_hub/hub_body_terminal.scad", params: ["mux_board_l", "mux_board_w", "mux_hole_inset"] },
  hub_lid_mux: { script: "sensor_hub/hub_lid_mux.scad", params: ["mux_board_l", "mux_board_w"] },
  sensor_box: { script: "breakout_box/sensor_box.scad", params: ["sensor_ix", "sensor_iy", "sensor_ih"] },
  sensor_lid: { script: "breakout_box/sensor_lid.scad", params: ["sensor_ix", "sensor_iy"] },
  perfboard: { script: "breakout_carrier/perfboard.scad", params: ["board_l", "board_w"] },
  carrier_body: { script: "breakout_carrier/carrier_body.scad", params: ["board_l", "board_w"] },
  carrier_lid: { script: "breakout_carrier/carrier_lid.scad", params: ["board_l", "board_w"] },
  feet: { script: "smart_pot/feet.scad", params: [] },
  port_blank: { script: "breakout_carrier/port_blank.scad", params: [] },
  hub_lid_humid: { script: "sensor_hub/hub_lid_humid.scad", params: [] },
};

const rangeLine = /^\s*([a-z][a-z0-9_]*)\s*=\s*([0-9.]+)\s*;\s*\/\/\s*\[([0-9.]+):([0-9.]+):([0-9.]+)\]/;

function walkScad(dir) {
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walkScad(full));
    else if (entry.name.endsWith(".scad")) out.push(full);
  }
  return out;
}

function loadDeclarations() {
  const decls = new Map();
  for (const file of walkScad(scriptsDir)) {
    for (const line of fs.readFileSync(file, "utf8").split("\n")) {
      const m = rangeLine.exec(line);
      if (!m) continue;
      const name = m[1];
      const value = { file: path.relative(scriptsDir, file), def: Number(m[2]), min: Number(m[3]), step: Number(m[4]), max: Number(m[5]) };
      if (decls.has(name)) {
        throw new Error(`parameter ${name} is declared with a customizer range in both ${decls.get(name).file} and ${value.file}`);
      }
      decls.set(name, value);
    }
  }
  return decls;
}

const badWarning = /WARNING:.*(unknown|undefined)/i;
const tmpOut = path.join(workDir, "out.stl");

function render(modelId, scriptFile, overrides) {
  fs.rmSync(tmpOut, { force: true });
  const args = ["--export-format=stl", ...overrides.map(([k, v]) => `-D${k}=${v}`), "-o", tmpOut, scriptFile];
  let output;
  let status = 0;
  try {
    output = execFileSync(process.execPath, [openscadJs, ...args], { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  } catch (err) {
    status = typeof err.status === "number" ? err.status : 1;
    output = `${err.stdout ?? ""}${err.stderr ?? ""}`;
  }
  if (output) {
    for (const line of output.split("\n")) {
      if (badWarning.test(line)) {
        throw new Error(`[${modelId}] OpenSCAD warned about an unknown/undefined variable: ${line.trim()}`);
      }
    }
  }
  if (status !== 0) {
    throw new Error(`[${modelId}] OpenSCAD exited with status ${status}\n${output ?? ""}`);
  }
  if (!fs.existsSync(tmpOut)) {
    throw new Error(`[${modelId}] OpenSCAD produced no STL\n${output ?? ""}`);
  }
  const data = fs.readFileSync(tmpOut);
  const facetMatches = data.toString("latin1").match(/facet normal/g);
  if (!facetMatches || facetMatches.length === 0) {
    throw new Error(`[${modelId}] STL has no facets\n${output ?? ""}`);
  }
  return crypto.createHash("sha256").update(data).digest("hex");
}

function formatNumber(v) {
  return Number.isInteger(v) ? String(v) : String(v);
}

function modelJobCount(model) {
  const n = model.params.length;
  return n === 0 ? 1 : 1 + n + 2;
}

// Greedily balance model render counts across Bazel shards.
function shardModels() {
  const total = Number(process.env.TEST_TOTAL_SHARDS ?? "1");
  const index = Number(process.env.TEST_SHARD_INDEX ?? "0");
  const names = Object.keys(models).sort((a, b) => {
    const diff = modelJobCount(models[b]) - modelJobCount(models[a]);
    return diff !== 0 ? diff : a.localeCompare(b);
  });
  const loads = Array.from({ length: total }, () => 0);
  const assigned = new Map();
  for (const name of names) {
    let best = 0;
    for (let i = 1; i < total; i++) {
      if (loads[i] < loads[best]) best = i;
    }
    assigned.set(name, best);
    loads[best] += modelJobCount(models[name]);
  }
  return names.filter((name) => assigned.get(name) === index);
}

const decls = loadDeclarations();
fs.mkdirSync(workDir, { recursive: true });
const selected = shardModels();
let renders = 0;

for (const modelId of selected) {
  const model = models[modelId];
  const scriptFile = path.join(scriptsDir, model.script);
  if (!fs.existsSync(scriptFile)) {
    throw new Error(`[${modelId}] packaged script ${model.script} is missing`);
  }
  const params = model.params.map((name) => {
    const decl = decls.get(name);
    if (!decl) {
      throw new Error(`[${modelId}] parameter ${name} has no customizer range declaration in the packaged scripts`);
    }
    return { name, ...decl };
  });

  const defaultHash = render(modelId, scriptFile, []);
  renders += 1;

  for (const p of params) {
    const nonDefault = p.max !== p.def ? p.max : p.min;
    if (nonDefault === p.def) {
      throw new Error(`[${modelId}] parameter ${p.name} has no non-default value in bounds`);
    }
    const hash = render(modelId, scriptFile, [[p.name, formatNumber(nonDefault)]]);
    renders += 1;
    if (hash === defaultHash) {
      throw new Error(`[${modelId}] parameter ${p.name}=${nonDefault} did not change the STL geometry`);
    }
  }

  if (params.length > 0) {
    const allMin = params.map((p) => [p.name, formatNumber(p.min)]);
    const allMax = params.map((p) => [p.name, formatNumber(p.max)]);
    const minHash = render(modelId, scriptFile, allMin);
    renders += 1;
    if (minHash === defaultHash) {
      throw new Error(`[${modelId}] all-min parameters did not change the STL geometry`);
    }
    const maxHash = render(modelId, scriptFile, allMax);
    renders += 1;
    if (maxHash === defaultHash) {
      throw new Error(`[${modelId}] all-max parameters did not change the STL geometry`);
    }
  }
}

console.log(`param_render_test: shard ${process.env.TEST_SHARD_INDEX ?? "0"}/${process.env.TEST_TOTAL_SHARDS ?? "1"} rendered ${selected.length} models (${renders} renders)`);
