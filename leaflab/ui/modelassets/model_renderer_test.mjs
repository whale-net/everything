// Node tests for model_renderer.js using a fake Worker factory. Verifies
// single-live-worker sequencing, stale-generation dropping, cancellation,
// error classification and recovery.
import assert from "node:assert/strict";
import { createRenderer } from "./model_renderer.js";

const tests = [];
const test = (name, fn) => tests.push([name, fn]);

function makeWorkerContext() {
	const ctx = { workers: [], live: 0, maxLive: 0, terminated: 0 };
	ctx.factory = (url) => {
		const worker = {
			url,
			onmessage: null,
			onerror: null,
			onmessageerror: null,
			posted: [],
			terminated: false,
			postMessage(message) {
				this.posted.push(message);
			},
			terminate() {
				if (this.terminated) {
					return;
				}
				this.terminated = true;
				ctx.terminated += 1;
				ctx.live -= 1;
			},
		};
		ctx.live += 1;
		ctx.maxLive = Math.max(ctx.maxLive, ctx.live);
		ctx.workers.push(worker);
		return worker;
	};
	return ctx;
}

function makeRenderer(ctx) {
	const states = [];
	const renderer = createRenderer({
		modelId: "smart_pot",
		assetBase: "http://localhost/models/assets/v1/",
		onState: (state) => states.push(state),
		workerFactory: ctx.factory,
	});
	return { renderer, states };
}

function succeed(worker, stlBytes = 64) {
	const generation = worker.posted.at(-1).generation;
	worker.onmessage?.({ data: { type: "result", generation, ok: true, stl: new ArrayBuffer(stlBytes) } });
}

function fail(worker, error) {
	const generation = worker.posted.at(-1).generation;
	worker.onmessage?.({ data: { type: "result", generation, ok: false, error } });
}

test("nothing is created until the first render", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	assert.equal(ctx.workers.length, 0);
	assert.equal(states.length, 0);
	renderer.dispose();
});

test("a render reports working then ready with its values and STL", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ liner_base_d: 95 });
	assert.equal(ctx.workers.length, 1);
	assert.equal(states.at(-1).state, "working");
	assert.deepEqual(states.at(-1).values, { liner_base_d: 95 });
	const worker = ctx.workers[0];
	assert.equal(worker.posted[0].type, "render");
	assert.equal(worker.posted[0].modelId, "smart_pot");
	const buffer = new ArrayBuffer(128);
	worker.onmessage({ data: { type: "result", generation: worker.posted[0].generation, ok: true, stl: buffer } });
	assert.equal(states.at(-1).state, "ready");
	assert.deepEqual(states.at(-1).values, { liner_base_d: 95 });
	assert.equal(states.at(-1).stl, buffer);
	assert.equal(ctx.live, 0);
	assert.equal(ctx.maxLive, 1);
});

test("ten edits during one render end on the last values with at most one live worker", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ version: 0 });
	const firstWorker = ctx.workers[0];
	const firstHandler = firstWorker.onmessage;
	for (let i = 1; i <= 10; i += 1) {
		renderer.render({ version: i });
		assert.equal(ctx.live, 1, `after edit ${i}`);
		assert.equal(ctx.maxLive, 1);
	}
	const finalWorker = ctx.workers.at(-1);
	assert.equal(finalWorker.posted[0].type, "render");
	assert.deepEqual(finalWorker.posted[0].values, { version: 10 });

	const beforeStale = states.length;
	// A stale result from the first, already terminated worker must be dropped.
	firstHandler({
		data: { type: "result", generation: finalWorker.posted[0].generation - 10, ok: true, stl: new ArrayBuffer(8) },
	});
	assert.equal(states.length, beforeStale);
	// A wrong-generation result from the current worker is also dropped.
	finalWorker.onmessage({ data: { type: "result", generation: 1, ok: true, stl: new ArrayBuffer(8) } });
	assert.equal(states.length, beforeStale);

	succeed(finalWorker, 16);
	assert.equal(states.at(-1).state, "ready");
	assert.deepEqual(states.at(-1).values, { version: 10 });
	assert.equal(ctx.live, 0);
});

test("a newer render drops an out-of-order result from the older worker", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ edit: 1 });
	const older = ctx.workers[0];
	const olderHandler = older.onmessage;
	const olderGeneration = older.posted[0].generation;
	renderer.render({ edit: 2 });
	const newer = ctx.workers[1];
	const before = states.length;
	olderHandler({ data: { type: "result", generation: olderGeneration, ok: true, stl: new ArrayBuffer(8) } });
	assert.equal(states.length, before);
	assert.equal(older.terminated, true);
	assert.equal(newer.terminated, false);
	succeed(newer, 32);
	assert.deepEqual(states.at(-1).values, { edit: 2 });
});

test("cancel terminates the live worker and reports cancelled", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ liner_base_d: 95 });
	const worker = ctx.workers[0];
	renderer.cancel();
	assert.equal(worker.terminated, true);
	assert.equal(ctx.live, 0);
	assert.equal(states.at(-1).state, "cancelled");
	assert.deepEqual(states.at(-1).values, { liner_base_d: 95 });
	// Cancelling again is safe and a later render still works.
	renderer.cancel();
	renderer.render({ liner_base_d: 100 });
	succeed(ctx.workers.at(-1));
	assert.equal(states.at(-1).state, "ready");
});

test("cancel after a worker has started rendering keeps the renderer usable", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ liner_base_d: 95 });
	const worker = ctx.workers[0];
	assert.equal(worker.posted.length, 1);
	renderer.cancel();
	assert.equal(worker.terminated, true);
	assert.equal(states.at(-1).state, "cancelled");
	const staleGeneration = worker.posted[0].generation;
	assert.equal(worker.onmessage, null);
	renderer.render({ liner_base_d: 110 });
	assert.equal(ctx.live, 1);
	succeed(ctx.workers.at(-1));
	assert.equal(states.at(-1).state, "ready");
	assert.deepEqual(states.at(-1).values, { liner_base_d: 110 });
	assert.notEqual(ctx.workers.at(-1).posted[0].generation, staleGeneration);
});

test("each error kind is reported and render works again after it", () => {
	for (const kind of ["download", "outdated", "memory", "script"]) {
		const ctx = makeWorkerContext();
		const { renderer, states } = makeRenderer(ctx);
		renderer.render({ liner_base_d: 95 });
		const worker = ctx.workers[0];
		fail(worker, { kind, message: `failure: ${kind}` });
		const failed = states.at(-1);
		assert.equal(failed.state, "failed", kind);
		assert.equal(failed.error.kind, kind);
		assert.equal(failed.error.message, `failure: ${kind}`);
		assert.equal(worker.terminated, true);
		assert.equal(ctx.live, 0);

		renderer.render({ liner_base_d: 100 });
		assert.equal(ctx.workers.length, 2, kind);
		succeed(ctx.workers[1]);
		assert.equal(states.at(-1).state, "ready", kind);
		assert.deepEqual(states.at(-1).values, { liner_base_d: 100 });
		assert.equal(ctx.maxLive, 1);
	}
});

test("unknown error kinds and missing STL become script failures", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ liner_base_d: 95 });
	fail(ctx.workers[0], { kind: "weird", message: "?" });
	assert.equal(states.at(-1).state, "failed");
	assert.equal(states.at(-1).error.kind, "script");

	renderer.render({ liner_base_d: 100 });
	ctx.workers[1].onmessage({
		data: { type: "result", generation: ctx.workers[1].posted[0].generation, ok: true },
	});
	assert.equal(states.at(-1).state, "failed");
	assert.equal(states.at(-1).error.kind, "script");
});

test("a worker that crashes reports memory or script and recovers", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ liner_base_d: 95 });
	ctx.workers[0].onerror({ message: "RangeError: out of memory" });
	assert.equal(states.at(-1).state, "failed");
	assert.equal(states.at(-1).error.kind, "memory");
	assert.equal(ctx.live, 0);

	renderer.render({ liner_base_d: 100 });
	ctx.workers[1].onerror({ message: "uncaught exception" });
	assert.equal(states.at(-1).state, "failed");
	assert.equal(states.at(-1).error.kind, "script");

	renderer.render({ liner_base_d: 105 });
	ctx.workers[2].onmessageerror?.({});
	assert.equal(states.at(-1).state, "failed");
	assert.equal(states.at(-1).error.kind, "script");

	renderer.render({ liner_base_d: 110 });
	succeed(ctx.workers[3]);
	assert.equal(states.at(-1).state, "ready");
});

test("a worker factory failure is reported and later renders recover", () => {
	let shouldThrow = true;
	const ctx = makeWorkerContext();
	const inner = ctx.factory;
	ctx.factory = (url) => {
		if (shouldThrow) {
			shouldThrow = false;
			throw new Error("worker blocked");
		}
		return inner(url);
	};
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ liner_base_d: 95 });
	assert.equal(states.at(-1).state, "failed");
	assert.equal(states.at(-1).error.kind, "download");
	assert.equal(ctx.live, 0);
	renderer.render({ liner_base_d: 100 });
	succeed(ctx.workers[0]);
	assert.equal(states.at(-1).state, "ready");
});

test("dispose terminates the live worker and refuses further renders", () => {
	const ctx = makeWorkerContext();
	const { renderer, states } = makeRenderer(ctx);
	renderer.render({ liner_base_d: 95 });
	renderer.dispose();
	assert.equal(ctx.workers[0].terminated, true);
	assert.equal(ctx.live, 0);
	assert.throws(() => renderer.render({ liner_base_d: 100 }), /disposed/);
	renderer.dispose();
	assert.equal(states.filter((s) => s.state === "ready").length, 0);
});

let passed = 0;
for (const [name, fn] of tests) {
	await fn();
	passed += 1;
	console.log(`ok ${passed} - ${name}`);
}
console.log(`${passed} model_renderer tests passed`);
