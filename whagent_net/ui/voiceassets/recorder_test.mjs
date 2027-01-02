import assert from "node:assert/strict";

import {
  AUDIO_BITS_PER_SECOND,
  MIME_PREFERENCES,
  RECORDER_STATES,
  RECORDING_END_EVENT,
  RECORDING_MAX_MS,
  RECORDING_START_EVENT,
  TRANSCRIPTION_TIMEOUT_MS,
  createRecorder,
} from "./recorder.js";

const tests = [];
function test(name, fn) {
  tests.push({ name, fn });
}

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

async function flushMicrotasks() {
  await Promise.resolve();
  await Promise.resolve();
  await new Promise((resolve) => setImmediate(resolve));
}

function makeClockScheduler(start = 1_000_000) {
  let nowMs = start;
  let nextId = 1;
  const timers = new Map();

  function setTimeoutFake(fn, ms) {
    const id = nextId++;
    timers.set(id, {
      id,
      due: nowMs + Math.max(0, Number(ms) || 0),
      fn,
    });
    return id;
  }

  function clearTimeoutFake(id) {
    timers.delete(id);
  }

  function runDue(limit) {
    while (true) {
      let best = null;
      for (const timer of timers.values()) {
        if (timer.due > limit) continue;
        if (
          !best ||
          timer.due < best.due ||
          (timer.due === best.due && timer.id < best.id)
        ) {
          best = timer;
        }
      }
      if (!best) break;
      timers.delete(best.id);
      if (nowMs < best.due) nowMs = best.due;
      best.fn();
    }
    if (nowMs < limit) nowMs = limit;
  }

  return {
    now: () => nowMs,
    setTimeout: setTimeoutFake,
    clearTimeout: clearTimeoutFake,
    advance(ms) {
      runDue(nowMs + ms);
    },
    advanceWithoutTimers(ms) {
      nowMs += ms;
    },
    flushDue() {
      runDue(nowMs);
    },
    pendingCount() {
      return timers.size;
    },
  };
}

function makeMediaRecorderClass(supported = [...MIME_PREFERENCES]) {
  const instances = [];
  let supportedTypes = supported;
  class FakeMediaRecorder {
    static isTypeSupported(type) {
      return supportedTypes.includes(type);
    }

    constructor(stream, options) {
      this.stream = stream;
      this.options = options || {};
      this.state = "inactive";
      this.ondataavailable = null;
      this.onstop = null;
      this.onerror = null;
      this.startCalls = 0;
      this.stopCalls = 0;
      instances.push(this);
    }

    start() {
      this.startCalls += 1;
      this.state = "recording";
    }

    emitChunk(data) {
      if (this.ondataavailable) this.ondataavailable({ data });
    }

    emitError() {
      if (this.onerror) this.onerror(new Error("recorder failed"));
    }

    stop() {
      this.stopCalls += 1;
      if (this.state === "inactive") return;
      this.state = "inactive";
      if (this.onstop) this.onstop();
    }
  }
  return {
    FakeMediaRecorder,
    instances,
    setSupported(next) {
      supportedTypes = next;
    },
  };
}

function makeStream() {
  const track = {
    stopped: false,
    stop() {
      this.stopped = true;
    },
  };
  return {
    track,
    getTracks() {
      return [track];
    },
  };
}

class FakeTextarea {
  constructor(value = "") {
    this.value = value;
    this.style = {};
    this.scrollHeight = 24;
    this.events = [];
  }

  dispatchEvent(event) {
    this.events.push(event);
    return true;
  }
}

class FakeBlob {
  constructor(parts, options = {}) {
    this.parts = parts;
    this.type = options.type || "";
  }
}

class FakeEvent {
  constructor(type, init = {}) {
    this.type = type;
    this.bubbles = !!init.bubbles;
  }
}

class FakeCustomEvent {
  constructor(type, init = {}) {
    this.type = type;
    this.detail = init.detail;
  }
}

function jsonResponse(
  body,
  { ok = true, status = 200, contentType = "application/json", url = "" } = {},
) {
  return {
    ok,
    status,
    url,
    headers: {
      get(name) {
        return name.toLowerCase() === "content-type" ? contentType : null;
      },
    },
    async json() {
      return body;
    },
    async text() {
      return typeof body === "string" ? body : JSON.stringify(body);
    },
  };
}

function buildHarness(overrides = {}) {
  const scheduler = overrides.scheduler || makeClockScheduler();
  const recorderClass =
    overrides.recorderClass || makeMediaRecorderClass(overrides.supported);
  const streams = [];
  const getUserMediaState = {
    impl:
      overrides.getUserMedia ||
      (async () => {
        const stream = makeStream();
        streams.push(stream);
        return stream;
      }),
  };
  const navigatorObj = overrides.navigator || {
    mediaDevices: {
      getUserMedia: (...args) => getUserMediaState.impl(...args),
    },
  };
  const textareaRef = {
    current: overrides.textarea || new FakeTextarea(overrides.initialValue || ""),
  };
  const domEvents = [];
  const fetchCalls = [];
  const pendingFetches = [];
  const aborterInstances = [];
  const onChangeStates = [];

  function fetchFn(url, options) {
    fetchCalls.push({ url, options });
    if (overrides.fetchImpl) return overrides.fetchImpl(url, options);
    const pending = deferred();
    pendingFetches.push(pending);
    return pending.promise;
  }

  class HarnessAbortController {
    constructor() {
      this.signal = { aborted: false };
      this.aborted = false;
      aborterInstances.push(this);
    }

    abort() {
      this.aborted = true;
      this.signal.aborted = true;
    }
  }

  const recorder = createRecorder({
    sessionId: overrides.sessionId || "sess-1",
    MediaRecorder: overrides.noMediaRecorder
      ? undefined
      : overrides.MediaRecorder || recorderClass.FakeMediaRecorder,
    navigator: navigatorObj,
    document: overrides.document || {
      dispatchEvent(event) {
        domEvents.push(event);
      },
    },
    fetch: overrides.noFetch ? undefined : fetchFn,
    AbortController: HarnessAbortController,
    Blob: FakeBlob,
    Event: FakeEvent,
    CustomEvent: FakeCustomEvent,
    setTimeout: scheduler.setTimeout,
    clearTimeout: scheduler.clearTimeout,
    now: scheduler.now,
    getTextarea: overrides.getTextarea || (() => textareaRef.current),
    onChange: (state) => onChangeStates.push(state),
  });

  return {
    recorder,
    scheduler,
    instances: recorderClass.instances,
    setSupported: recorderClass.setSupported,
    streams,
    streamRef: streams,
    navigatorObj,
    setGetUserMedia(impl) {
      getUserMediaState.impl = impl;
    },
    textareaRef,
    domEvents,
    fetchCalls,
    pendingFetches,
    aborterInstances,
    onChangeStates,
  };
}

async function startRecording(h) {
  const state = await h.recorder.start();
  assert.equal(state.status, RECORDER_STATES.RECORDING);
  const mediaRecorder = h.instances[h.instances.length - 1];
  assert.ok(mediaRecorder, "expected a MediaRecorder instance");
  assert.equal(mediaRecorder.options.audioBitsPerSecond, AUDIO_BITS_PER_SECOND);
  return mediaRecorder;
}

async function resolvePending(h, response) {
  assert.ok(h.pendingFetches.length > 0, "expected a pending transcription request");
  h.pendingFetches[h.pendingFetches.length - 1].resolve(response);
  await flushMicrotasks();
}

test("box 'abc' plus transcription 'def' becomes 'abc def' without sending a turn", async () => {
  const h = buildHarness({ initialValue: "abc" });
  const rec = await startRecording(h);
  assert.ok(
    h.onChangeStates.some((s) => s.status === RECORDER_STATES.RECORDING),
    "recording state should be observable",
  );
  assert.ok(
    h.domEvents.some((e) => e.type === RECORDING_START_EVENT),
    "recording start event should be dispatched",
  );

  rec.emitChunk("audio-chunk");
  const stopping = h.recorder.stop();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  assert.ok(
    h.onChangeStates.some((s) => s.status === RECORDER_STATES.TRANSCRIBING),
    "transcribing state should be observable",
  );

  const call = h.fetchCalls[0];
  assert.equal(call.url, "/sessions/sess-1/transcriptions");
  assert.equal(call.options.method, "POST");
  assert.equal(call.options.credentials, "same-origin");
  assert.equal(call.options.headers["Content-Type"], MIME_PREFERENCES[0]);
  assert.ok(call.options.body instanceof FakeBlob);
  assert.deepEqual(call.options.body.parts, ["audio-chunk"]);
  assert.equal(call.options.body.type, MIME_PREFERENCES[0]);

  await resolvePending(h, jsonResponse({ text: "def" }));
  await stopping;

  const textarea = h.textareaRef.current;
  assert.equal(textarea.value, "abc def");
  assert.ok(
    textarea.events.some((e) => e.type === "input" && e.bubbles === true),
    "insertion should dispatch an input event for the textarea resize handler",
  );
  assert.equal(h.recorder.getState().status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.match(h.recorder.getState().message, /Transcription added/);
  assert.equal(
    h.fetchCalls.some((c) => c.url.includes("/turns")),
    false,
    "transcription must never post a turn",
  );
  assert.equal(h.streams[0].track.stopped, true, "microphone should be released");
  assert.ok(
    h.domEvents.some((e) => e.type === RECORDING_END_EVENT),
    "recording end event should be dispatched",
  );
});

test("typing during transcription is kept and the text is appended after it", async () => {
  const h = buildHarness({ initialValue: "abc" });
  const rec = await startRecording(h);
  rec.emitChunk("audio");
  const stopping = h.recorder.stop();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);

  h.textareaRef.current.value = "abc typed during transcription";
  await resolvePending(h, jsonResponse({ text: "def" }));
  await stopping;

  assert.equal(h.textareaRef.current.value, "abc typed during transcription def");
  assert.equal(
    h.fetchCalls.some((c) => c.url.includes("/turns")),
    false,
  );
});

test("cancel during recording sends no request, leaves the box unchanged, and releases the mic", async () => {
  const h = buildHarness({ initialValue: "keep me" });
  const rec = await startRecording(h);
  rec.emitChunk("ignored-audio");

  const state = await h.recorder.cancel();

  assert.equal(state.status, RECORDER_STATES.IDLE);
  assert.equal(h.fetchCalls.length, 0);
  assert.equal(h.textareaRef.current.value, "keep me");
  assert.equal(h.streams[0].track.stopped, true);
  assert.ok(h.domEvents.some((e) => e.type === RECORDING_END_EVENT));
  assert.equal(h.instances[0].state, "inactive");
});

test("cancel while asking for the microphone rejects the late stream without recording", async () => {
  const streamDeferred = deferred();
  const h = buildHarness({ getUserMedia: () => streamDeferred.promise });
  const starting = h.recorder.start();
  await flushMicrotasks();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.ASKING);

  const state = await h.recorder.cancel();
  assert.equal(state.status, RECORDER_STATES.IDLE);

  const stream = makeStream();
  streamDeferred.resolve(stream);
  await starting;
  await flushMicrotasks();

  assert.equal(stream.track.stopped, true);
  assert.equal(h.instances.length, 0);
  assert.equal(h.fetchCalls.length, 0);
  assert.equal(h.recorder.getState().status, RECORDER_STATES.IDLE);
});

test("a composer swap during recording loses nothing and inserts into the new textarea", async () => {
  const firstTextarea = new FakeTextarea("first box");
  const h = buildHarness({ textarea: firstTextarea });
  const rec = await startRecording(h);
  rec.emitChunk("chunk-one");
  rec.emitChunk("chunk-two");

  const secondTextarea = new FakeTextarea("new box");
  h.textareaRef.current = secondTextarea;
  assert.equal(h.recorder.getState().status, RECORDER_STATES.RECORDING);

  const stopping = h.recorder.stop();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  assert.deepEqual(h.fetchCalls[0].options.body.parts, ["chunk-one", "chunk-two"]);

  await resolvePending(h, jsonResponse({ text: "dictated" }));
  await stopping;

  assert.equal(secondTextarea.value, "new box dictated");
  assert.equal(firstTextarea.value, "first box");
  assert.ok(secondTextarea.events.some((e) => e.type === "input"));
});

test("auto-stop fires at 5:00 when timers run normally and uploads every chunk", async () => {
  const h = buildHarness({ initialValue: "before" });
  const rec = await startRecording(h);
  rec.emitChunk("one");
  rec.emitChunk("two");

  h.scheduler.advance(RECORDING_MAX_MS - 1000);
  assert.equal(h.recorder.getState().status, RECORDER_STATES.RECORDING);
  assert.equal(rec.stopCalls, 0);

  h.scheduler.advance(1000);
  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(state.limitReached, true);
  assert.equal(state.elapsedMs, RECORDING_MAX_MS);
  assert.match(state.message, /5-minute limit/);
  assert.equal(rec.stopCalls, 1);
  assert.equal(h.fetchCalls.length, 1);
  assert.deepEqual(h.fetchCalls[0].options.body.parts, ["one", "two"]);

  await resolvePending(h, jsonResponse({ text: "full recording" }));
  await flushMicrotasks();

  assert.equal(h.textareaRef.current.value, "before full recording");
  assert.match(h.recorder.getState().message, /5-minute limit/);
  assert.match(h.recorder.getState().message, /Transcription added/);
});

test("auto-stop measures real elapsed time when timers were throttled", async () => {
  const h = buildHarness({ initialValue: "note" });
  const rec = await startRecording(h);
  rec.emitChunk("a");
  rec.emitChunk("b");
  rec.emitChunk("c");

  h.scheduler.advanceWithoutTimers(RECORDING_MAX_MS + 30000);
  assert.equal(
    h.recorder.getState().status,
    RECORDER_STATES.RECORDING,
    "throttled timers have not fired yet",
  );
  assert.equal(rec.stopCalls, 0);

  h.scheduler.flushDue();
  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(state.limitReached, true);
  assert.equal(state.elapsedMs, RECORDING_MAX_MS);
  assert.match(state.message, /5-minute limit/);
  assert.equal(rec.stopCalls, 1);
  assert.equal(h.fetchCalls.length, 1);
  assert.deepEqual(h.fetchCalls[0].options.body.parts, ["a", "b", "c"]);

  await resolvePending(h, jsonResponse({ text: "whole take" }));
  await flushMicrotasks();
  assert.equal(h.textareaRef.current.value, "note whole take");
  assert.match(h.recorder.getState().message, /5-minute limit/);
});

test("permission denied, no microphone, and missing recording APIs each show their own message and retry succeeds", async () => {
  const permission = buildHarness();
  permission.setGetUserMedia(async () => {
    const error = new Error("blocked");
    error.name = "NotAllowedError";
    throw error;
  });
  const permissionState = await permission.recorder.start();
  assert.equal(permissionState.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(permissionState.error, "permission-denied");
  assert.match(permissionState.message, /site settings/);
  assert.equal(permission.fetchCalls.length, 0);
  assert.equal(permission.textareaRef.current.value, "");

  permission.textareaRef.current.value = "typing still works";
  assert.equal(permission.textareaRef.current.value, "typing still works");
  permission.setGetUserMedia(async () => {
    const stream = makeStream();
    permission.streams.push(stream);
    return stream;
  });
  const permissionRetry = await permission.recorder.start();
  assert.equal(permissionRetry.status, RECORDER_STATES.RECORDING);

  const missingMic = buildHarness();
  missingMic.setGetUserMedia(async () => {
    const error = new Error("none");
    error.name = "NotFoundError";
    throw error;
  });
  const missingState = await missingMic.recorder.start();
  assert.equal(missingState.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(missingState.error, "no-microphone");
  assert.match(missingState.message, /No microphone/);
  assert.equal(missingMic.fetchCalls.length, 0);
  missingMic.setGetUserMedia(async () => {
    const stream = makeStream();
    missingMic.streams.push(stream);
    return stream;
  });
  const missingRetry = await missingMic.recorder.start();
  assert.equal(missingRetry.status, RECORDER_STATES.RECORDING);

  const unsupported = buildHarness({ navigator: {} });
  const unsupportedState = await unsupported.recorder.start();
  assert.equal(unsupportedState.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(unsupportedState.error, "unsupported");
  assert.match(unsupportedState.message, /cannot record/);
  assert.match(unsupportedState.message, /HTTPS/);
  assert.equal(unsupported.fetchCalls.length, 0);

  unsupported.navigatorObj.mediaDevices = {
    getUserMedia: async () => {
      const stream = makeStream();
      unsupported.streams.push(stream);
      return stream;
    },
  };
  const unsupportedRetry = await unsupported.recorder.start();
  assert.equal(unsupportedRetry.status, RECORDER_STATES.RECORDING);

  const messages = new Set([
    permissionState.message,
    missingState.message,
    unsupportedState.message,
  ]);
  assert.equal(messages.size, 3, "each microphone problem needs its own message");
});

test("a browser with no MediaRecorder API says so without touching the box", async () => {
  const h = buildHarness({ noMediaRecorder: true, initialValue: "typed" });
  const state = await h.recorder.start();
  assert.equal(state.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(state.error, "unsupported");
  assert.match(state.message, /cannot record/);
  assert.match(state.message, /HTTPS/);
  assert.equal(h.textareaRef.current.value, "typed");
  assert.equal(h.fetchCalls.length, 0);
});

test("with only audio/mp4 supported, recording and upload use audio/mp4", async () => {
  const h = buildHarness({ supported: ["audio/mp4"] });
  const rec = await startRecording(h);
  assert.equal(rec.options.mimeType, "audio/mp4");
  rec.emitChunk("mp4-chunk");
  const stopping = h.recorder.stop();
  assert.equal(h.fetchCalls[0].options.headers["Content-Type"], "audio/mp4");
  assert.equal(h.fetchCalls[0].options.body.type, "audio/mp4");
  assert.deepEqual(h.fetchCalls[0].options.body.parts, ["mp4-chunk"]);

  await resolvePending(h, jsonResponse({ text: "safari words" }));
  await stopping;
  assert.equal(h.textareaRef.current.value, "safari words");
});

test("failed, empty, network-failed and sign-in responses leave the box unchanged", async () => {
  const cases = [
    {
      name: "server error",
      response: () => jsonResponse({ error: "upstream busy" }, { ok: false, status: 502 }),
      error: "failed",
      message: /Transcription failed: upstream busy/,
    },
    {
      name: "empty speech",
      response: () => jsonResponse({ text: "   \n" }),
      error: "no-speech",
      message: /No speech was heard/,
    },
    {
      name: "sign-in redirect",
      response: () =>
        jsonResponse("<html>sign in</html>", {
          contentType: "text/html; charset=utf-8",
          url: "/auth/login",
        }),
      error: "signin",
      message: /redirected to sign in/,
    },
  ];

  for (const item of cases) {
    const h = buildHarness({ initialValue: "unchanged" });
    const rec = await startRecording(h);
    rec.emitChunk("take");
    const stopping = h.recorder.stop();
    await resolvePending(h, item.response());
    await stopping;

    const state = h.recorder.getState();
    assert.equal(state.status, RECORDER_STATES.MESSAGE_SHOWN, item.name);
    assert.equal(state.error, item.error, item.name);
    assert.match(state.message, item.message, item.name);
    assert.equal(h.textareaRef.current.value, "unchanged", item.name);
    assert.equal(
      h.fetchCalls.some((c) => c.url.includes("/turns")),
      false,
      `${item.name} must not send a turn`,
    );
  }

  const network = buildHarness({ initialValue: "unchanged" });
  const rec = await startRecording(network);
  rec.emitChunk("take");
  const stopping = network.recorder.stop();
  network.pendingFetches[0].reject(new Error("network down"));
  await flushMicrotasks();
  await stopping;
  const state = network.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(state.error, "failed");
  assert.match(state.message, /Transcription failed/);
  assert.equal(network.textareaRef.current.value, "unchanged");
});

test("transcription times out at 60 seconds and a late answer inserts nothing", async () => {
  const h = buildHarness({ initialValue: "keep" });
  const rec = await startRecording(h);
  rec.emitChunk("take");
  const stopping = h.recorder.stop();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);

  h.scheduler.advance(TRANSCRIPTION_TIMEOUT_MS - 1);
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  h.scheduler.advance(1);

  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(state.error, "timeout");
  assert.match(state.message, /60 seconds/);
  assert.equal(h.textareaRef.current.value, "keep");
  const lastAborter = h.aborterInstances[h.aborterInstances.length - 1];
  assert.equal(lastAborter.aborted, true);
  assert.equal(lastAborter.signal.aborted, true);

  await resolvePending(h, jsonResponse({ text: "too late" }));
  await stopping;
  assert.equal(h.textareaRef.current.value, "keep");
  assert.equal(h.recorder.getState().error, "timeout");
});

test("leaving the page during recording and transcribing releases the mic and aborts upload", async () => {
  const record = buildHarness();
  const rec = await startRecording(record);
  rec.emitChunk("take");
  assert.equal(record.streams[0].track.stopped, false);
  record.recorder.dispose();
  assert.equal(record.streams[0].track.stopped, true);
  assert.equal(record.recorder.getState().status, RECORDER_STATES.IDLE);
  assert.equal(record.fetchCalls.length, 0);

  const upload = buildHarness();
  const uploadRec = await startRecording(upload);
  uploadRec.emitChunk("take");
  upload.recorder.stop();
  upload.recorder.dispose();
  const lastAborter = upload.aborterInstances[upload.aborterInstances.length - 1];
  assert.equal(lastAborter.aborted, true);
  await resolvePending(upload, jsonResponse({ text: "late" }));
  assert.equal(upload.textareaRef.current.value, "");
});

test("a recorder error reports failure, releases the microphone, and allows a retry", async () => {
  const h = buildHarness();
  const rec = await startRecording(h);
  rec.emitError();

  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(state.error, "recording-failed");
  assert.match(state.message, /Recording failed/);
  assert.equal(h.streams[0].track.stopped, true);
  assert.equal(h.fetchCalls.length, 0);
  assert.ok(h.domEvents.some((e) => e.type === RECORDING_END_EVENT));

  const retryRec = await startRecording(h);
  assert.equal(retryRec.startCalls, 1);
  assert.equal(retryRec.options.mimeType, MIME_PREFERENCES[0]);
});

test("recorder exposes the documented constants and starts idle", () => {
  assert.equal(RECORDER_STATES.IDLE, "idle");
  assert.equal(RECORDING_MAX_MS, 5 * 60 * 1000);
  assert.equal(TRANSCRIPTION_TIMEOUT_MS, 60 * 1000);
  assert.deepEqual(MIME_PREFERENCES, [
    "audio/webm;codecs=opus",
    "audio/webm",
    "audio/mp4",
  ]);
  const recorder = createRecorder({ sessionId: "sess-1" });
  assert.equal(recorder.getState().status, RECORDER_STATES.IDLE);
  assert.equal(recorder.getState().sessionId, "sess-1");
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
  console.error(`${failed} of ${tests.length} recorder tests failed`);
  process.exit(1);
}
console.log(`all ${tests.length} recorder tests passed`);
