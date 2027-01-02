import assert from "node:assert/strict";

import {
  AUTO_STOP_CALIBRATION_MS,
  AUTO_STOP_NOISE_FACTOR,
  AUTO_STOP_SAMPLE_MS,
  AUTO_STOP_SILENCE_MS,
  AUTO_STOP_SPEECH_LEVEL,
  AUTO_STOP_SPEECH_MS,
  AUTO_STOP_SPEECH_WINDOW_MS,
  createSilenceDetector,
} from "./auto_stop.js";
import { createLevelSource } from "./level_source.js";

const tests = [];
function test(name, fn) {
  tests.push({ name, fn });
}

const LOUD = AUTO_STOP_SPEECH_LEVEL * 5;
const QUIET = 0;
const FLOOR = 0.001;
const CALIBRATION_SAMPLES =
  Math.ceil(AUTO_STOP_CALIBRATION_MS / AUTO_STOP_SAMPLE_MS) + 1;

function calibrationFloor(level = FLOOR) {
  return Array(CALIBRATION_SAMPLES).fill(level);
}

function feedSamples(detector, levels, startMs = 0, stepMs = AUTO_STOP_SAMPLE_MS) {
  let at = startMs;
  const stops = [];
  for (const level of levels) {
    at += stepMs;
    detector.feed(level, at);
    if (detector.shouldStop(at)) stops.push(at);
  }
  return { stops, at };
}

function makeFakeStream() {
  return {
    getTracks() {
      return [{ stop() {} }];
    },
  };
}

test("auto-stop constants expose the documented defaults", () => {
  assert.equal(AUTO_STOP_SILENCE_MS, 2000);
  assert.equal(AUTO_STOP_SPEECH_MS, 300);
  assert.equal(AUTO_STOP_SAMPLE_MS, 50);
  assert.ok(AUTO_STOP_SPEECH_WINDOW_MS >= AUTO_STOP_SPEECH_MS);
  assert.ok(AUTO_STOP_CALIBRATION_MS > 0 && AUTO_STOP_CALIBRATION_MS <= 500);
  assert.ok(AUTO_STOP_NOISE_FACTOR > 1);
  assert.equal(typeof AUTO_STOP_SPEECH_LEVEL, "number");
  assert.ok(AUTO_STOP_SPEECH_LEVEL > 0 && AUTO_STOP_SPEECH_LEVEL < 1);
  assert.ok(
    AUTO_STOP_SPEECH_LEVEL >= 0.005 && AUTO_STOP_SPEECH_LEVEL <= 0.006,
    "absolute speech floor should match realistic microphone levels",
  );
});

test("speech then 2 s of quiet fires shouldStop exactly once", () => {
  const detector = createSilenceDetector();
  const calibration = calibrationFloor();
  // 10 loud samples = 500 ms of speech.
  const speech = Array(10).fill(LOUD);
  const { stops } = feedSamples(detector, [
    ...calibration,
    ...speech,
    ...Array(80).fill(QUIET),
  ]);
  const lastSpeech = (calibration.length + speech.length) * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(stops, [lastSpeech + AUTO_STOP_SILENCE_MS]);

  assert.equal(detector.shouldStop(60_000), false, "must not fire twice");
  detector.feed(LOUD, 60_050);
  detector.feed(QUIET, 60_100);
  assert.equal(
    detector.shouldStop(70_000),
    false,
    "a later speech burst does not re-arm without reset",
  );
});

test("quiet before any speech has been heard never stops, even for 10 s", () => {
  const detector = createSilenceDetector();
  const { stops, at } = feedSamples(detector, Array(200).fill(QUIET));
  assert.deepEqual(stops, []);
  assert.equal(at, 10_000);

  // Speech after the long quiet still starts the trailing-silence timer.
  const speechStart = at;
  const speech = Array(8).fill(LOUD);
  const afterSpeech = feedSamples(detector, [...speech, ...Array(60).fill(QUIET)], at);
  const lastSpeech = speechStart + speech.length * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(afterSpeech.stops, [lastSpeech + AUTO_STOP_SILENCE_MS]);
});

test("a burst shorter than AUTO_STOP_SPEECH_MS never counts as speech", () => {
  const detector = createSilenceDetector();
  // 5 loud samples = 250 ms, below the 300 ms speech window.
  const brief = Array(5).fill(LOUD);
  const { stops } = feedSamples(detector, [
    ...calibrationFloor(),
    ...brief,
    ...Array(200).fill(QUIET),
  ]);
  assert.deepEqual(stops, [], "a brief blip must not arm auto-stop");
});

test("brief dropouts between syllables still arm speech inside the speech window", () => {
  const detector = createSilenceDetector();
  const pre = calibrationFloor();
  const levels = [
    ...pre,
    ...Array(3).fill(LOUD), // 150 ms
    ...Array(2).fill(QUIET), // 100 ms dropout
    ...Array(3).fill(LOUD), // 150 ms more: 300 ms inside 800 ms
    ...Array(80).fill(QUIET),
  ];
  const { stops } = feedSamples(detector, levels);
  const lastAbove = (pre.length + 8) * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(stops, [lastAbove + AUTO_STOP_SILENCE_MS]);
});

test("a pause shorter than AUTO_STOP_SILENCE_MS does not stop", () => {
  const detector = createSilenceDetector();
  const pre = calibrationFloor();
  const levels = [
    ...pre,
    ...Array(10).fill(LOUD), // speech, ends at 500 after calibration
    ...Array(39).fill(QUIET), // 1950 ms of quiet
    LOUD, // speaker resumes
    ...Array(39).fill(QUIET), // 1950 ms of quiet again
    QUIET, // 2000 ms of quiet
    ...Array(20).fill(QUIET),
  ];
  const { stops } = feedSamples(detector, levels);
  const shift = pre.length * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(stops, [4500 + shift]);
});

test("noise hovering around the threshold while speaking does not stop", () => {
  const detector = createSilenceDetector();
  const pre = calibrationFloor();
  const threshold = Math.max(
    AUTO_STOP_SPEECH_LEVEL,
    FLOOR * AUTO_STOP_NOISE_FACTOR,
  );
  const above = threshold * 1.1;
  const below = threshold * 0.9;
  const hovering = [];
  // 100 samples = 5 s alternating above and below the threshold.
  for (let i = 0; i < 100; i += 1) hovering.push(i % 2 === 0 ? above : below);
  const levels = [
    ...pre,
    ...Array(10).fill(LOUD),
    ...hovering,
    ...Array(60).fill(QUIET),
  ];
  const { stops } = feedSamples(detector, levels);
  // Last hovering sample is above; 2 s of true quiet follows it.
  const lastAbove =
    (pre.length + 10 + hovering.length - 1) * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(stops, [lastAbove + AUTO_STOP_SILENCE_MS]);
});

test("quiet-mic speech over a quiet floor fires after 2 s of quiet", () => {
  const detector = createSilenceDetector();
  const floor = 0.001;
  const quietSpeech = 0.008;
  const pre = calibrationFloor(floor);
  const speech = Array(12).fill(quietSpeech);
  const { stops } = feedSamples(detector, [
    ...pre,
    ...speech,
    ...Array(80).fill(floor),
  ]);
  const lastSpeech = (pre.length + speech.length) * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(stops, [lastSpeech + AUTO_STOP_SILENCE_MS]);
  const diagnostics = detector.getDiagnostics();
  assert.equal(diagnostics.calibrated, true);
  assert.ok(Math.abs(diagnostics.noiseFloor - floor) < 1e-9);
});

test("a noisy room stops after speech returns to the floor", () => {
  const detector = createSilenceDetector();
  const floor = 0.01;
  const noisySpeech = 0.06;
  const pre = calibrationFloor(floor);
  const speech = Array(12).fill(noisySpeech);
  const { stops } = feedSamples(detector, [
    ...pre,
    ...speech,
    ...Array(80).fill(floor),
  ]);
  const lastSpeech = (pre.length + speech.length) * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(stops, [lastSpeech + AUTO_STOP_SILENCE_MS]);
  assert.ok(
    detector.getDiagnostics().threshold >= floor * AUTO_STOP_NOISE_FACTOR,
  );
});

test("noise hovering around the calibrated threshold never fires", () => {
  const detector = createSilenceDetector();
  const floor = 0.01;
  const pre = calibrationFloor(floor);
  const threshold = Math.max(
    AUTO_STOP_SPEECH_LEVEL,
    floor * AUTO_STOP_NOISE_FACTOR,
  );
  const hovering = [];
  for (let i = 0; i < 200; i += 1) {
    hovering.push(i % 2 === 0 ? threshold * 1.1 : threshold * 0.9);
  }
  const { stops } = feedSamples(detector, [...pre, ...hovering]);
  assert.deepEqual(stops, []);
});

test("reset clears a fired detector and the speech history", () => {
  const detector = createSilenceDetector();
  feedSamples(detector, [
    ...calibrationFloor(),
    ...Array(10).fill(LOUD),
    ...Array(60).fill(QUIET),
  ]);
  assert.equal(detector.shouldStop(10_000), false, "already fired once");

  detector.reset();
  assert.equal(detector.shouldStop(10_000), false);
  const quietOnly = feedSamples(detector, Array(100).fill(QUIET), 10_000);
  assert.deepEqual(quietOnly.stops, [], "reset must forget earlier speech");

  const again = feedSamples(
    detector,
    [...Array(10).fill(LOUD), ...Array(60).fill(QUIET)],
    quietOnly.at,
  );
  const speechStart = quietOnly.at;
  const lastSpeech = speechStart + 10 * AUTO_STOP_SAMPLE_MS;
  assert.deepEqual(again.stops, [lastSpeech + AUTO_STOP_SILENCE_MS]);
});

test("custom thresholds, speech window and silence duration are honoured", () => {
  const detector = createSilenceDetector({
    speechLevel: 0.5,
    speechMs: 100,
    silenceMs: 500,
  });
  // 0.4 is below the custom threshold, so these quiet samples never arm it.
  assert.equal(feedSamples(detector, [0.4, 0.4, 0.4]).stops.length, 0);
  // 0.5 for three 50 ms samples reaches 100 ms of speech at t=300.
  detector.feed(0.5, 200);
  detector.feed(0.5, 250);
  detector.feed(0.5, 300);
  detector.feed(0, 350);
  assert.equal(detector.shouldStop(799), false);
  assert.equal(detector.shouldStop(800), true);
  assert.equal(detector.shouldStop(1000), false, "fires once");
});

test("non-finite levels and timestamps are treated as silence", () => {
  const detector = createSilenceDetector();
  assert.doesNotThrow(() => {
    detector.feed(Number.NaN, 100);
    detector.feed(Number.POSITIVE_INFINITY, 150);
    detector.feed(undefined, undefined);
    detector.shouldStop(Number.NaN);
  });
  assert.equal(detector.shouldStop(5000), false);
});

function makeFakeAudioContext(options = {}) {
  const log = [];
  const samples = options.samples || new Float32Array([0.5, -0.5, 0.5, -0.5]);
  const analyser = {
    fftSize: 0,
    getFloatTimeDomainData(buffer) {
      if (options.throwOnRead) throw new Error("cannot read");
      for (let i = 0; i < buffer.length; i += 1) {
        buffer[i] = samples[i % samples.length];
      }
    },
    connect(target) {
      log.push(["analyser.connect", target]);
    },
    disconnect() {
      log.push(["analyser.disconnect"]);
    },
  };
  const source = {
    connect(target) {
      log.push(["source.connect", target]);
    },
    disconnect() {
      log.push(["source.disconnect"]);
    },
  };
  const gain = {
    gain: { value: 1 },
    connect(target) {
      log.push(["gain.connect", target]);
    },
    disconnect() {
      log.push(["gain.disconnect"]);
    },
  };
  const context = {
    state: options.state || "running",
    destination: { kind: "speakers" },
    resumeCalls: 0,
    closeCalls: 0,
    createMediaStreamSource() {
      if (options.throwOnSource) throw new Error("no source");
      log.push(["createMediaStreamSource"]);
      return source;
    },
    createAnalyser() {
      return analyser;
    },
    createGain() {
      return gain;
    },
    resume() {
      context.resumeCalls += 1;
      if (typeof options.onResume === "function") {
        return options.onResume(context);
      }
      if (options.unlockOnResume) context.state = "running";
      return Promise.resolve();
    },
    close() {
      context.closeCalls += 1;
      log.push(["context.close"]);
      return Promise.resolve();
    },
  };
  return { context, source, analyser, gain, log };
}

function makeFakeDocument() {
  const listeners = new Map();
  return {
    listeners,
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      const set = listeners.get(type);
      if (set) set.delete(fn);
    },
    fire(type, event = { type }) {
      const set = listeners.get(type);
      if (set) {
        for (const fn of [...set]) fn(event);
      }
    },
    listenerCount(type) {
      const set = listeners.get(type);
      return set ? set.size : 0;
    },
  };
}

test("createLevelSource returns null when audio analysis is unavailable or has no stream", () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "AudioContext");
  delete globalThis.AudioContext;
  try {
    assert.equal(
      createLevelSource(makeFakeStream(), { AudioContext: undefined }),
      null,
    );
  } finally {
    if (previous) Object.defineProperty(globalThis, "AudioContext", previous);
  }

  const fake = makeFakeAudioContext();
  class FakeAudioContext {
    constructor() {
      return fake.context;
    }
  }
  assert.equal(createLevelSource(null, { AudioContext: FakeAudioContext }), null);
  assert.equal(fake.context.closeCalls, 0);
});

test("createLevelSource builds an analyser graph, reports RMS and closes once", () => {
  const fake = makeFakeAudioContext({
    samples: new Float32Array([0.5, -0.5, 0.5, -0.5]),
  });
  class FakeAudioContext {
    constructor() {
      return fake.context;
    }
  }
  const handle = createLevelSource(makeFakeStream(), {
    AudioContext: FakeAudioContext,
  });
  assert.ok(handle);
  assert.equal(handle.isRunning(), true);
  assert.equal(fake.analyser.fftSize, 2048);
  assert.equal(fake.gain.gain.value, 0, "microphone audio must not echo to speakers");
  assert.deepEqual(fake.log, [
    ["createMediaStreamSource"],
    ["source.connect", fake.analyser],
    ["analyser.connect", fake.gain],
    ["gain.connect", fake.context.destination],
  ]);

  assert.equal(handle.sample(), 0.5);

  handle.close();
  assert.equal(fake.context.closeCalls, 1);
  assert.equal(
    fake.log.filter((entry) => entry[0] === "source.disconnect").length,
    1,
  );
  assert.equal(
    fake.log.filter((entry) => entry[0] === "analyser.disconnect").length,
    1,
  );
  assert.equal(
    fake.log.filter((entry) => entry[0] === "gain.disconnect").length,
    1,
  );

  handle.close();
  assert.equal(fake.context.closeCalls, 1, "close must be idempotent");
  assert.equal(handle.sample(), 0, "a closed handle reports silence");
  assert.equal(handle.isRunning(), false, "a closed handle is not running");
});

test("createLevelSource uses an AudioContext already unlocked on the click gesture", () => {
  const fake = makeFakeAudioContext({ state: "running" });
  class ThrowingAudioContext {
    constructor() {
      throw new Error("must reuse the gesture-created context");
    }
  }
  const handle = createLevelSource(makeFakeStream(), {
    AudioContext: ThrowingAudioContext,
    context: fake.context,
  });
  assert.ok(handle);
  assert.equal(handle.isRunning(), true);
  handle.close();
  assert.equal(fake.context.closeCalls, 1);
});

test("createLevelSource resumes a suspended context and reads cleanly at zero", () => {
  const fake = makeFakeAudioContext({
    state: "suspended",
    unlockOnResume: true,
    samples: new Float32Array([0, 0, 0, 0]),
  });
  class FakeAudioContext {
    constructor() {
      return fake.context;
    }
  }
  const handle = createLevelSource(makeFakeStream(), {
    AudioContext: FakeAudioContext,
  });
  assert.ok(handle);
  assert.equal(fake.context.resumeCalls, 1);
  assert.equal(handle.isRunning(), true);
  assert.equal(handle.sample(), 0);
  handle.close();
});

test("createLevelSource retries resume on later user gestures until the context runs", () => {
  const fake = makeFakeAudioContext({
    state: "suspended",
    onResume(context) {
      if (context.resumeCalls >= 2) context.state = "running";
      return Promise.resolve();
    },
  });
  class FakeAudioContext {
    constructor() {
      return fake.context;
    }
  }
  const doc = makeFakeDocument();
  const handle = createLevelSource(makeFakeStream(), {
    AudioContext: FakeAudioContext,
    document: doc,
  });
  assert.ok(handle);
  assert.equal(fake.context.resumeCalls, 1);
  assert.equal(handle.isRunning(), false, "suspended context is not running");
  assert.equal(handle.sample(), 0);

  doc.fire("click");
  assert.equal(fake.context.resumeCalls, 2, "a gesture retries resume");
  assert.equal(handle.isRunning(), true);
  assert.equal(handle.sample(), 0.5);

  doc.fire("keydown");
  assert.equal(fake.context.resumeCalls, 2, "a running context is left alone");

  handle.close();
  assert.equal(handle.isRunning(), false);
  for (const type of ["click", "keydown", "pointerdown", "touchstart", "mousedown"]) {
    assert.equal(doc.listenerCount(type), 0, `${type} listener removed on close`);
  }
});

test("a context that never runs reports not running and never auto-stops", () => {
  const fake = makeFakeAudioContext({
    state: "suspended",
    onResume() {
      return new Promise(() => {});
    },
  });
  class FakeAudioContext {
    constructor() {
      return fake.context;
    }
  }
  const doc = makeFakeDocument();
  const handle = createLevelSource(makeFakeStream(), {
    AudioContext: FakeAudioContext,
    document: doc,
  });
  assert.ok(handle);
  assert.equal(handle.isRunning(), false);
  doc.fire("click");
  doc.fire("keydown");
  assert.equal(fake.context.resumeCalls, 3, "each gesture retries resume");
  assert.equal(handle.isRunning(), false, "a context that never resumes stays not running");

  const detector = createSilenceDetector();
  const stops = [];
  let at = 0;
  for (let i = 0; i < 200; i += 1) {
    at += AUTO_STOP_SAMPLE_MS;
    detector.feed(handle.sample(), at);
    if (detector.shouldStop(at)) stops.push(at);
  }
  assert.deepEqual(stops, []);
  assert.equal(detector.getDiagnostics().peakLevel, 0);
  handle.close();
});

test("createLevelSource returns null and closes the context when the graph cannot be built", () => {
  const fake = makeFakeAudioContext({ throwOnSource: true });
  class FakeAudioContext {
    constructor() {
      return fake.context;
    }
  }
  const handle = createLevelSource(makeFakeStream(), {
    AudioContext: FakeAudioContext,
  });
  assert.equal(handle, null);
  assert.equal(fake.context.closeCalls, 1);
});

test("createLevelSource reports silence when reading the analyser throws", () => {
  const fake = makeFakeAudioContext({ throwOnRead: true });
  class FakeAudioContext {
    constructor() {
      return fake.context;
    }
  }
  const handle = createLevelSource(makeFakeStream(), {
    AudioContext: FakeAudioContext,
  });
  assert.ok(handle);
  assert.equal(handle.sample(), 0);
  handle.close();
});

let failed = 0;
for (const { name, fn } of tests) {
  try {
    await fn();
    console.log(`ok - ${name}`);
  } catch (err) {
    failed += 1;
    console.error(`not ok - ${name}`);
    console.error(err && err.stack ? err.stack : err);
  }
}
if (failed > 0) {
  console.error(`${failed} of ${tests.length} auto-stop tests failed`);
  process.exit(1);
}
console.log(`all ${tests.length} auto-stop tests passed`);
