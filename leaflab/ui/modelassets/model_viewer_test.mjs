// Node tests for model_viewer.js with an injectable fake renderer.
// Scaffold phase: interface shape check; behaviour tests land in Testing.
import assert from "node:assert/strict";
import { mountViewer } from "./model_viewer.js";

assert.equal(typeof mountViewer, "function", "mountViewer export missing");

const element = { hidden: true, querySelector: () => null };
const viewer = mountViewer(element, {});
assert.equal(typeof viewer.load, "function", "load missing");
assert.equal(typeof viewer.resetView, "function", "resetView missing");
assert.equal(typeof viewer.dispose, "function", "dispose missing");
await viewer.load(new Uint8Array());
viewer.resetView();
viewer.dispose();
