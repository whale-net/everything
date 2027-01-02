import assert from "node:assert/strict";

import {
  AUTO_STOP_SAMPLE_MS,
  AUTO_STOP_SILENCE_MS,
  AUTO_STOP_SPEECH_LEVEL,
  AUTO_STOP_SPEECH_MS,
  createSilenceDetector,
} from "./auto_stop.js";
import { createLevelSource } from "./level_source.js";

const tests = [];
function test(name, fn) {
  tests.push({ name, fn });
}

const LOUD = AUTO_STOP_SPEECH_LEVEL * 5;
const QUIET = 0;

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
  assert.equal(typeof AUTO_STOP_SPEECH_LEVEL, "number");
  assert.ok(AUTO_STOP_SPEECH_LEVEL > 0 && AUTO_STOP_SPEECH_LEVEL < 1);
});

test("speech then 2 s of quiet fires shouldStop exactly once", () => {
  const detector = createSilenceDetector();
  // 10 loud samples = 500 ms of speech, ending at t=500.
  const speech = Array(10).fill(LOUD);
  const { stops } = feedSamples(detector, [...speech, ...Array(80).fill(QUIET)]);
  assert.deepEqual(stops, [500 + AUTO_STOP_SILENCE_MS]);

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
  const { stops } = feedSamples(detector, [...brief, ...Array(200).fill(QUIET)]);
  assert.deepEqual(stops, [], "a brief blip must not arm auto-stop");
});

test("a pause shorter than AUTO_STOP_SILENCE_MS does not stop", () => {
  const detector = createSilenceDetector();
  const levels = [
    ...Array(10).fill(LOUD), // speech, ends at 500
    ...Array(39).fill(QUIET), // 1950 ms of quiet, ends at 2450
    LOUD, // speaker resumes at 2500
    ...Array(39).fill(QUIET), // 1950 ms of quiet again, ends at 4450
    QUIET, // 2000 ms of quiet at 4500
    ...Array(20).fill(QUIET),
  ];
  const { stops } = feedSamples(detector, levels);
  assert.deepEqual(stops, [4500]);
});

test("noise hovering around the threshold while speaking does not stop", () => {
  const detector = createSilenceDetector();
  const above = AUTO_STOP_SPEECH_LEVEL * 1.1;
  const below = AUTO_STOP_SPEECH_LEVEL * 0.9;
  const hovering = [];
  // 100 samples = 5 s alternating above and below the threshold.
  for (let i = 0; i < 100; i += 1) hovering.push(i % 2 === 0 ? above : below);
  const levels = [
    ...Array(10).fill(LOUD),
    ...hovering,
    ...Array(60).fill(QUIET),
  ];
  const { stops } = feedSamples(detector, levels);
  // Last hovering sample is above at t=5450; 2 s of true quiet ends at 7450.
  assert.deepEqual(stops, [5450 + AUTO_STOP_SILENCE_MS]);
});

test("reset clears a fired detector and the speech history", () => {
  const detector = createSilenceDetector();
  feedSamples(detector, [...Array(10).fill(LOUD), ...Array(60).fill(QUIET)]);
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
});

test("createLevelSource resumes a suspended context and reads cleanly at zero", () => {
  const fake = makeFakeAudioContext({
    state: "suspended",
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
  assert.equal(handle.sample(), 0);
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
