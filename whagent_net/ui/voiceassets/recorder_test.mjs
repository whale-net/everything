import assert from "node:assert/strict";

import { AUDIO_TTL_MS } from "./audio_store.js";
import {
  AUTO_STOP_CALIBRATION_MS,
  AUTO_STOP_NOISE_FACTOR,
  AUTO_STOP_SAMPLE_MS,
  AUTO_STOP_SILENCE_MS,
  AUTO_STOP_SPEECH_LEVEL,
} from "./auto_stop.js";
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

function makeFakeAudioStore(clock, options = {}) {
  const entries = new Map();
  const state = {
    unavailable: !!options.unavailable,
    putCalls: 0,
    listCalls: 0,
    removeCalls: 0,
  };

  function keyOf(kind, key) {
    return `${kind}\u0000${key}`;
  }

  function cloneEntry(entry) {
    const blob =
      entry.blob instanceof FakeBlob
        ? new FakeBlob([...entry.blob.parts], { type: entry.blob.type })
        : entry.blob;
    return {
      kind: entry.kind,
      key: entry.key,
      sessionId: entry.sessionId,
      blob,
      mimeType: entry.mimeType,
      createdAt: entry.createdAt,
    };
  }

  function fail() {
    return Promise.reject(new Error("audio store unavailable"));
  }

  return {
    state,
    put(entry) {
      state.putCalls += 1;
      if (state.unavailable) return fail();
      const id = keyOf(entry.kind, entry.key);
      const existing = entries.get(id);
      entries.set(id, {
        kind: entry.kind,
        key: entry.key,
        sessionId: entry.sessionId,
        blob: entry.blob,
        mimeType: entry.mimeType,
        createdAt: existing ? existing.createdAt : clock.now(),
      });
      return Promise.resolve();
    },
    list(kind, sessionId) {
      state.listCalls += 1;
      if (state.unavailable) return fail();
      const now = clock.now();
      const out = [];
      for (const [id, entry] of entries) {
        if (now - entry.createdAt >= AUDIO_TTL_MS) {
          entries.delete(id);
          continue;
        }
        if (entry.kind === kind && entry.sessionId === sessionId) {
          out.push(cloneEntry(entry));
        }
      }
      out.sort((a, b) => a.createdAt - b.createdAt);
      return Promise.resolve(out);
    },
    remove(kind, key) {
      state.removeCalls += 1;
      if (state.unavailable) return fail();
      entries.delete(keyOf(kind, key));
      return Promise.resolve();
    },
    entries() {
      return [...entries.values()].map(cloneEntry);
    },
    count() {
      return entries.size;
    },
  };
}

function makeFakeDocument(domEvents) {
  const listeners = new Map();
  return {
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      const set = listeners.get(type);
      if (set) set.delete(fn);
    },
    dispatchEvent(event) {
      domEvents.push(event);
      const set = listeners.get(event && event.type);
      if (set) {
        for (const fn of [...set]) fn(event);
      }
      return true;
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

function makeScriptedLevelSource(levelAt) {
  const state = { closeCalls: 0, sampleCalls: 0, stream: null };
  return {
    state,
    factory(stream) {
      state.stream = stream;
      return {
        sample() {
          state.sampleCalls += 1;
          const elapsed = state.sampleCalls * AUTO_STOP_SAMPLE_MS;
          return levelAt(elapsed, state.sampleCalls);
        },
        close() {
          state.closeCalls += 1;
        },
      };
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

  const documentObj = overrides.document || makeFakeDocument(domEvents);
  const composerForm = overrides.composerForm || null;
  const recorder = createRecorder({
    sessionId: overrides.sessionId || "sess-1",
    MediaRecorder: overrides.noMediaRecorder
      ? undefined
      : overrides.MediaRecorder || recorderClass.FakeMediaRecorder,
    navigator: navigatorObj,
    document: documentObj,
    audioStore: overrides.audioStore || null,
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
    ...(overrides.levelSource ? { levelSource: overrides.levelSource } : {}),
    ...(overrides.getPref ? { getPref: overrides.getPref } : {}),
    ...(composerForm ? { getComposerForm: () => composerForm } : {}),
  });

  return {
    recorder,
    documentObj,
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
    composerForm,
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

test("failed, empty, whitespace-only and timeout keep the recording and retry resends the same bytes", async () => {
  const scenarios = [
    {
      name: "server failure",
      fail: async (h) => {
        await resolvePending(
          h,
          jsonResponse({ error: "upstream busy" }, { ok: false, status: 502 }),
        );
      },
      error: "failed",
      message: /Transcription failed: upstream busy/,
    },
    {
      name: "empty text",
      fail: async (h) => resolvePending(h, jsonResponse({ text: "" })),
      error: "no-speech",
      message: /No speech was heard/,
    },
    {
      name: "whitespace-only text",
      fail: async (h) => resolvePending(h, jsonResponse({ text: " \n\t " })),
      error: "no-speech",
      message: /No speech was heard/,
    },
    {
      name: "timeout",
      fail: async (h) => {
        h.scheduler.advance(TRANSCRIPTION_TIMEOUT_MS);
        await flushMicrotasks();
      },
      error: "timeout",
      message: /60 seconds/,
    },
  ];

  for (const scenario of scenarios) {
    const scheduler = makeClockScheduler();
    const audioStore = makeFakeAudioStore(scheduler);
    const h = buildHarness({
      scheduler,
      audioStore,
      initialValue: "unchanged",
    });
    const rec = await startRecording(h);
    rec.emitChunk("chunk-a");
    rec.emitChunk("chunk-b");
    const stopping = h.recorder.stop();
    assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING, scenario.name);
    await flushMicrotasks();
    assert.equal(h.fetchCalls.length, 1, `${scenario.name} uploads once`);

    await scenario.fail(h);
    await stopping;

    let state = h.recorder.getState();
    assert.equal(state.status, RECORDER_STATES.MESSAGE_SHOWN, scenario.name);
    assert.equal(state.error, scenario.error, scenario.name);
    assert.match(state.message, scenario.message, scenario.name);
    assert.equal(state.canRetry, true, `${scenario.name} keeps the recording`);
    assert.equal(h.textareaRef.current.value, "unchanged", scenario.name);
    assert.equal(
      h.fetchCalls.some((c) => c.url.includes("/turns")),
      false,
      `${scenario.name} sends nothing`,
    );

    const stored = audioStore.entries();
    assert.equal(stored.length, 1, `${scenario.name} stores one recording`);
    assert.equal(stored[0].kind, "recording", scenario.name);
    assert.equal(stored[0].sessionId, "sess-1", scenario.name);
    assert.equal(stored[0].mimeType, MIME_PREFERENCES[0], scenario.name);
    assert.deepEqual(stored[0].blob.parts, ["chunk-a", "chunk-b"], scenario.name);

    const firstCall = h.fetchCalls[0];
    const retrying = h.recorder.retry();
    assert.equal(h.fetchCalls.length, 2, `${scenario.name} retry makes a new request`);
    const retryCall = h.fetchCalls[1];
    assert.equal(retryCall.url, "/sessions/sess-1/transcriptions", scenario.name);
    assert.equal(retryCall.options.method, "POST", scenario.name);
    assert.equal(
      retryCall.options.headers["Content-Type"],
      firstCall.options.headers["Content-Type"],
      scenario.name,
    );
    assert.deepEqual(
      retryCall.options.body.parts,
      firstCall.options.body.parts,
      `${scenario.name} retry sends the identical bytes`,
    );
    assert.equal(
      retryCall.options.body.type,
      firstCall.options.body.type,
      `${scenario.name} retry sends the identical type`,
    );
    assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING, scenario.name);

    await resolvePending(h, jsonResponse({ text: "recovered words" }));
    await retrying;

    state = h.recorder.getState();
    assert.equal(state.status, RECORDER_STATES.MESSAGE_SHOWN, scenario.name);
    assert.equal(state.error, "", scenario.name);
    assert.equal(state.canRetry, false, scenario.name);
    assert.equal(h.textareaRef.current.value, "unchanged recovered words", scenario.name);
    assert.equal(audioStore.count(), 0, `${scenario.name} empties the store on success`);
    assert.equal(
      h.fetchCalls.some((c) => c.url.includes("/turns")),
      false,
      `${scenario.name} sends no turn`,
    );
  }
});

test("reloading after a failure offers Retry and retry success inserts the text and empties the store", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const first = buildHarness({ scheduler, audioStore, initialValue: "kept" });
  const rec = await startRecording(first);
  rec.emitChunk("reload-audio");
  const stopping = first.recorder.stop();
  await flushMicrotasks();
  await resolvePending(first, jsonResponse({ error: "busy" }, { ok: false, status: 503 }));
  await stopping;
  assert.equal(first.recorder.getState().canRetry, true);
  assert.equal(audioStore.count(), 1);
  first.recorder.dispose();

  const reloaded = buildHarness({ scheduler, audioStore, initialValue: "" });
  await flushMicrotasks();
  const loaded = reloaded.recorder.getState();
  assert.equal(loaded.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(loaded.canRetry, true);
  assert.equal(reloaded.textareaRef.current.value, "");
  assert.equal(reloaded.fetchCalls.length, 0, "reload must not resend on its own");

  const retrying = reloaded.recorder.retry();
  assert.equal(reloaded.fetchCalls.length, 1);
  assert.equal(reloaded.fetchCalls[0].url, "/sessions/sess-1/transcriptions");
  assert.equal(reloaded.fetchCalls[0].options.headers["Content-Type"], MIME_PREFERENCES[0]);
  assert.deepEqual(reloaded.fetchCalls[0].options.body.parts, ["reload-audio"]);
  await resolvePending(reloaded, jsonResponse({ text: "after reload" }));
  await retrying;

  assert.equal(reloaded.textareaRef.current.value, "after reload");
  assert.equal(reloaded.recorder.getState().canRetry, false);
  assert.equal(audioStore.count(), 0);
});

test("reloading during an upload offers Retry with the same recording", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const first = buildHarness({ scheduler, audioStore });
  const rec = await startRecording(first);
  rec.emitChunk("mid-upload");
  first.recorder.stop();
  await flushMicrotasks();
  assert.equal(first.fetchCalls.length, 1, "upload started");
  assert.equal(first.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  first.recorder.dispose();

  const reloaded = buildHarness({ scheduler, audioStore });
  await flushMicrotasks();
  assert.equal(reloaded.recorder.getState().canRetry, true);
  assert.equal(audioStore.count(), 1);

  const retrying = reloaded.recorder.retry();
  assert.equal(reloaded.fetchCalls.length, 1);
  assert.deepEqual(reloaded.fetchCalls[0].options.body.parts, ["mid-upload"]);
  await resolvePending(reloaded, jsonResponse({ text: "finished" }));
  await retrying;
  assert.equal(reloaded.textareaRef.current.value, "finished");
  assert.equal(audioStore.count(), 0);
});

test("Discard empties the store and sends nothing; cancel during recording stores nothing", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const h = buildHarness({ scheduler, audioStore, initialValue: "keep" });
  const rec = await startRecording(h);
  rec.emitChunk("to-discard");
  const stopping = h.recorder.stop();
  await flushMicrotasks();
  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await stopping;
  assert.equal(audioStore.count(), 1);

  const state = await h.recorder.discard();
  assert.equal(state.status, RECORDER_STATES.IDLE);
  assert.equal(state.canRetry, false);
  assert.equal(h.textareaRef.current.value, "keep");
  assert.equal(audioStore.count(), 0);
  assert.equal(h.fetchCalls.length, 1, "discard sends nothing new");
  assert.equal(h.fetchCalls.some((c) => c.url.includes("/turns")), false);

  const cancelStore = makeFakeAudioStore(scheduler);
  const cancelling = buildHarness({ scheduler, audioStore: cancelStore, initialValue: "keep too" });
  const cancelRec = await startRecording(cancelling);
  cancelRec.emitChunk("cancelled-audio");
  const cancelState = await cancelling.recorder.cancel();
  await flushMicrotasks();
  assert.equal(cancelState.status, RECORDER_STATES.IDLE);
  assert.equal(cancelStore.state.putCalls, 0);
  assert.equal(cancelStore.count(), 0);
  assert.equal(cancelling.fetchCalls.length, 0);
  assert.equal(cancelling.textareaRef.current.value, "keep too");
});

test("an answer arriving after the timeout inserts nothing and the recording stays kept", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const h = buildHarness({ scheduler, audioStore, initialValue: "keep" });
  const rec = await startRecording(h);
  rec.emitChunk("slow-audio");
  const stopping = h.recorder.stop();
  await flushMicrotasks();
  assert.equal(h.fetchCalls.length, 1);

  scheduler.advance(TRANSCRIPTION_TIMEOUT_MS);
  await stopping;
  assert.equal(h.recorder.getState().error, "timeout");
  assert.equal(h.recorder.getState().canRetry, true);
  const aborter = h.aborterInstances[h.aborterInstances.length - 1];
  assert.equal(aborter.aborted, true);

  await resolvePending(h, jsonResponse({ text: "too late" }));
  assert.equal(h.textareaRef.current.value, "keep");
  assert.equal(h.recorder.getState().error, "timeout");
  assert.equal(audioStore.count(), 1);
});

test("a kept recording disappears at 24 hours, after sign-out in another tab, and on reload after expiry", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const h = buildHarness({ scheduler, audioStore });
  const rec = await startRecording(h);
  rec.emitChunk("expiring-audio");
  const stopping = h.recorder.stop();
  await flushMicrotasks();
  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await stopping;
  assert.equal(h.recorder.getState().canRetry, true);

  scheduler.advance(AUDIO_TTL_MS - 1);
  assert.equal(h.recorder.getState().canRetry, true, "still kept one ms before 24 hours");
  scheduler.advance(1);
  await flushMicrotasks();
  const expired = h.recorder.getState();
  assert.equal(expired.canRetry, false);
  assert.equal(expired.status, RECORDER_STATES.IDLE);
  assert.equal(audioStore.count(), 0);

  const signoutScheduler = makeClockScheduler();
  const signoutStore = makeFakeAudioStore(signoutScheduler);
  const other = buildHarness({ scheduler: signoutScheduler, audioStore: signoutStore });
  const otherRec = await startRecording(other);
  otherRec.emitChunk("signout-audio");
  const otherStopping = other.recorder.stop();
  await flushMicrotasks();
  await resolvePending(other, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await otherStopping;
  assert.equal(other.recorder.getState().canRetry, true);
  assert.equal(signoutStore.count(), 1);

  other.documentObj.dispatchEvent({
    type: "voice:audio-clear",
    detail: { userKey: "issuer|subject" },
  });
  await flushMicrotasks();
  assert.equal(other.recorder.getState().canRetry, false);
  assert.equal(other.recorder.getState().status, RECORDER_STATES.IDLE);
  assert.equal(signoutStore.count(), 0);

  const reloadScheduler = makeClockScheduler();
  const reloadStore = makeFakeAudioStore(reloadScheduler);
  const stale = buildHarness({ scheduler: reloadScheduler, audioStore: reloadStore });
  const staleRec = await startRecording(stale);
  staleRec.emitChunk("stale-audio");
  const staleStopping = stale.recorder.stop();
  await flushMicrotasks();
  await resolvePending(stale, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await staleStopping;
  stale.recorder.dispose();
  reloadScheduler.advance(AUDIO_TTL_MS);

  const afterExpiry = buildHarness({ scheduler: reloadScheduler, audioStore: reloadStore });
  await flushMicrotasks();
  assert.equal(afterExpiry.recorder.getState().canRetry, false);
  assert.equal(afterExpiry.recorder.getState().status, RECORDER_STATES.IDLE);
  assert.equal(reloadStore.count(), 0);
});

test("retrying a kept recording does not extend its 24-hour life", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const h = buildHarness({ scheduler, audioStore });
  const rec = await startRecording(h);
  rec.emitChunk("short-life");
  const stopping = h.recorder.stop();
  await flushMicrotasks();
  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await stopping;

  scheduler.advance(12 * 60 * 60 * 1000);
  const retrying = h.recorder.retry();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await retrying;
  assert.equal(h.recorder.getState().canRetry, true);

  scheduler.advance(12 * 60 * 60 * 1000 - 1);
  assert.equal(h.recorder.getState().canRetry, true);
  scheduler.advance(1);
  await flushMicrotasks();
  assert.equal(h.recorder.getState().canRetry, false);
  assert.equal(audioStore.count(), 0);
});

test("a kept recording appears only on its own session's page", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const owner = buildHarness({ scheduler, audioStore, sessionId: "sess-owned" });
  const rec = await startRecording(owner);
  rec.emitChunk("owned-audio");
  const stopping = owner.recorder.stop();
  await flushMicrotasks();
  assert.equal(owner.fetchCalls[0].url, "/sessions/sess-owned/transcriptions");
  await resolvePending(owner, jsonResponse({ text: "" }));
  await stopping;
  assert.equal(owner.recorder.getState().canRetry, true);
  owner.recorder.dispose();

  const other = buildHarness({ scheduler, audioStore, sessionId: "sess-other" });
  await flushMicrotasks();
  assert.equal(other.recorder.getState().canRetry, false);
  assert.equal(other.recorder.getState().status, RECORDER_STATES.IDLE);

  const same = buildHarness({ scheduler, audioStore, sessionId: "sess-owned" });
  await flushMicrotasks();
  assert.equal(same.recorder.getState().canRetry, true);
  assert.equal(same.recorder.getState().status, RECORDER_STATES.MESSAGE_SHOWN);
});

test("starting a recording while one is kept asks the operator to retry or discard it first", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const h = buildHarness({ scheduler, audioStore, initialValue: "box" });
  const rec = await startRecording(h);
  rec.emitChunk("waiting-audio");
  const stopping = h.recorder.stop();
  await flushMicrotasks();
  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await stopping;
  const before = h.fetchCalls.length;

  const blocked = await h.recorder.start();
  assert.equal(blocked.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(blocked.error, "kept-recording");
  assert.match(blocked.message, /Retry or discard/);
  assert.equal(blocked.canRetry, true);
  assert.equal(h.instances.length, 1, "no new MediaRecorder is started");
  assert.equal(h.fetchCalls.length, before);
  assert.equal(audioStore.count(), 1);
  assert.equal(h.textareaRef.current.value, "box");
});

test("when the audio store is unavailable, retry still works until the page is left", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler, { unavailable: true });
  const h = buildHarness({ scheduler, audioStore, initialValue: "box" });
  const rec = await startRecording(h);
  rec.emitChunk("memory-audio");
  const stopping = h.recorder.stop();
  await flushMicrotasks();
  assert.equal(h.fetchCalls.length, 1, "upload still starts without the store");
  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await stopping;
  assert.equal(h.recorder.getState().canRetry, true);
  assert.equal(audioStore.count(), 0);

  const retrying = h.recorder.retry();
  assert.equal(h.fetchCalls.length, 2);
  assert.equal(h.fetchCalls[1].options.headers["Content-Type"], MIME_PREFERENCES[0]);
  assert.deepEqual(h.fetchCalls[1].options.body.parts, ["memory-audio"]);
  await resolvePending(h, jsonResponse({ text: "memory retry" }));
  await retrying;
  assert.equal(h.textareaRef.current.value, "box memory retry");
  assert.equal(h.recorder.getState().canRetry, false);

  const reloaded = buildHarness({
    scheduler,
    audioStore: makeFakeAudioStore(scheduler, { unavailable: true }),
  });
  await flushMicrotasks();
  assert.equal(reloaded.recorder.getState().canRetry, false);
});

test("recording start and end events fire on stopped, cancelled, limit and error", async () => {
  function countEvents(h, type) {
    return h.domEvents.filter((event) => event.type === type).length;
  }

  const stopped = buildHarness();
  await startRecording(stopped);
  assert.equal(countEvents(stopped, RECORDING_START_EVENT), 1);
  const stopping = stopped.recorder.stop();
  assert.equal(countEvents(stopped, RECORDING_END_EVENT), 1, "stop fires recording-end");
  await resolvePending(stopped, jsonResponse({ text: "stopped" }));
  await stopping;
  assert.equal(countEvents(stopped, RECORDING_END_EVENT), 1);

  const cancelled = buildHarness();
  await startRecording(cancelled);
  assert.equal(countEvents(cancelled, RECORDING_START_EVENT), 1);
  await cancelled.recorder.cancel();
  assert.equal(countEvents(cancelled, RECORDING_END_EVENT), 1, "cancel fires recording-end");

  const limited = buildHarness();
  await startRecording(limited);
  assert.equal(countEvents(limited, RECORDING_START_EVENT), 1);
  limited.scheduler.advance(RECORDING_MAX_MS);
  assert.equal(limited.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(countEvents(limited, RECORDING_END_EVENT), 1, "5-minute limit fires recording-end");

  const errored = buildHarness();
  const erroredRec = await startRecording(errored);
  assert.equal(countEvents(errored, RECORDING_START_EVENT), 1);
  erroredRec.emitError();
  assert.equal(countEvents(errored, RECORDING_END_EVENT), 1, "error fires recording-end");
});

function countRecordingEvents(h, type) {
  return h.domEvents.filter((event) => event.type === type).length;
}

test("silence auto-stop ends the recording, uploads the same bytes, inserts the text and auto-sends once", async () => {
  const scheduler = makeClockScheduler();
  const calibrationEnd = AUTO_STOP_CALIBRATION_MS + AUTO_STOP_SAMPLE_MS;
  const loud = AUTO_STOP_SPEECH_LEVEL * 10;
  const levels = makeScriptedLevelSource((ms) => {
    if (ms <= calibrationEnd) return 0;
    if (ms <= 1000) return loud;
    return 0;
  });
  const pref = makePrefHandle(true);
  const textarea = new FakeTextarea("existing");
  const submitted = [];
  const composerForm = {
    submitCalls: 0,
    requestSubmit() {
      this.submitCalls += 1;
      submitted.push(textarea.value);
    },
  };
  const h = buildHarness({
    scheduler,
    textarea,
    levelSource: levels.factory,
    composerForm,
    getPref: pref.getPref,
  });
  const rec = await startRecording(h);
  rec.emitChunk("one");
  rec.emitChunk("two");

  scheduler.advance(2900);
  assert.equal(
    h.recorder.getState().status,
    RECORDER_STATES.RECORDING,
    "1.9 s of silence must not stop the recording",
  );
  scheduler.advance(200);

  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(state.message, "Recording stopped because you stopped speaking.");
  assert.equal(state.limitReached, false);
  assert.ok(
    h.onChangeStates.some(
      (s) =>
        s.status === RECORDER_STATES.TRANSCRIBING &&
        s.message === "Recording stopped because you stopped speaking.",
    ),
    "the auto-stop status should be announced while transcribing",
  );
  assert.equal(rec.stopCalls, 1);
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.streams[0].track.stopped, true, "microphone should be released");
  assert.equal(countRecordingEvents(h, RECORDING_END_EVENT), 1);

  assert.equal(h.fetchCalls.length, 1);
  const call = h.fetchCalls[0];
  assert.equal(call.url, "/sessions/sess-1/transcriptions");
  assert.equal(call.options.method, "POST");
  assert.equal(call.options.body.type, MIME_PREFERENCES[0]);
  assert.deepEqual(call.options.body.parts, ["one", "two"]);

  const samplesAtStop = levels.state.sampleCalls;
  scheduler.advance(10_000);
  assert.equal(levels.state.sampleCalls, samplesAtStop, "no sampling after auto-stop");
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.fetchCalls.length, 1, "a second auto-stop cannot start another upload");
  assert.equal(countRecordingEvents(h, RECORDING_END_EVENT), 1);

  await resolvePending(h, jsonResponse({ text: "spoken words" }));
  await flushMicrotasks();
  assert.equal(textarea.value, "existing spoken words");
  assert.equal(composerForm.submitCalls, 1, "with auto-send on exactly one submit");
  assert.deepEqual(submitted, ["existing spoken words"]);
  assert.equal(h.fetchCalls.some((c) => c.url.includes("/turns")), false);
  const finalState = h.recorder.getState();
  assert.equal(finalState.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(
    finalState.message,
    "Recording stopped because you stopped speaking. Transcription added.",
  );
  assert.equal(countRecordingEvents(h, RECORDING_END_EVENT), 1);
});

test("silence from the start of a recording never auto-stops it after 10 s", async () => {
  const scheduler = makeClockScheduler();
  const levels = makeScriptedLevelSource(() => 0);
  const h = buildHarness({
    scheduler,
    levelSource: levels.factory,
    initialValue: "box",
  });
  const rec = await startRecording(h);
  rec.emitChunk("quiet audio");

  scheduler.advance(10_000);
  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.RECORDING);
  assert.equal(state.elapsedMs, 10_000);
  assert.equal(h.fetchCalls.length, 0);
  assert.equal(levels.state.closeCalls, 0);
  assert.equal(h.streams[0].track.stopped, false);

  const stopping = h.recorder.stop();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(h.recorder.getState().message, "", "manual stop keeps its current message");
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.streams[0].track.stopped, true);
  await resolvePending(h, jsonResponse({ text: "quiet words" }));
  await stopping;
  assert.equal(h.textareaRef.current.value, "box quiet words");
  assert.equal(h.recorder.getState().message, "Transcription added.");
  assert.equal(countRecordingEvents(h, RECORDING_END_EVENT), 1);
});

test("auto-stop fires at realistic quiet-mic levels over a quiet floor", async () => {
  const scheduler = makeClockScheduler();
  const calibrationEnd = AUTO_STOP_CALIBRATION_MS + AUTO_STOP_SAMPLE_MS;
  const floor = 0.001;
  const quietSpeech = 0.008;
  const levels = makeScriptedLevelSource((ms) => {
    if (ms <= calibrationEnd) return floor;
    if (ms <= 1000) return quietSpeech;
    return floor;
  });
  const h = buildHarness({ scheduler, levelSource: levels.factory });
  const rec = await startRecording(h);
  rec.emitChunk("quiet mic");

  scheduler.advance(2900);
  assert.equal(
    h.recorder.getState().status,
    RECORDER_STATES.RECORDING,
    "1.9 s of quiet after quiet speech must not stop the recording",
  );
  scheduler.advance(200);
  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(state.message, "Recording stopped because you stopped speaking.");
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.streams[0].track.stopped, true);
  const diagnostics = h.recorder.getDiagnostics();
  assert.equal(diagnostics.levelRunning, true);
  assert.ok(diagnostics.level.noiseFloor <= floor + 1e-9);
  assert.ok(diagnostics.level.peakLevel >= quietSpeech);
  await resolvePending(h, jsonResponse({ text: "quiet words" }));
});

test("a level source suspended at first only auto-stops after a click unlocks it", async () => {
  const scheduler = makeClockScheduler();
  const calibrationEnd = AUTO_STOP_CALIBRATION_MS + AUTO_STOP_SAMPLE_MS;
  const sourceState = { running: false, sampleCalls: 0, closeCalls: 0 };
  let h = null;
  const levels = {
    state: sourceState,
    factory(stream) {
      h.documentObj.addEventListener("click", () => {
        sourceState.running = true;
      });
      return {
        sample() {
          sourceState.sampleCalls += 1;
          const ms = sourceState.sampleCalls * AUTO_STOP_SAMPLE_MS;
          if (ms <= calibrationEnd) return 0.001;
          if (ms <= 1000) return 0.008;
          return 0.001;
        },
        isRunning() {
          return sourceState.running;
        },
        close() {
          sourceState.closeCalls += 1;
        },
      };
    },
  };
  h = buildHarness({ scheduler, levelSource: levels.factory });
  const rec = await startRecording(h);
  rec.emitChunk("locked first");

  scheduler.advance(3000);
  assert.equal(h.recorder.getState().status, RECORDER_STATES.RECORDING);
  assert.equal(
    sourceState.sampleCalls,
    0,
    "a suspended context must not feed fake silence",
  );
  assert.equal(h.recorder.getDiagnostics().levelRunning, false);

  h.documentObj.dispatchEvent(new FakeEvent("click"));
  assert.equal(sourceState.running, true);
  scheduler.advance(2900);
  assert.equal(
    h.recorder.getState().status,
    RECORDER_STATES.RECORDING,
    "1.9 s of silence after unlocked quiet speech must not stop the recording",
  );
  scheduler.advance(200);
  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(state.message, "Recording stopped because you stopped speaking.");
  assert.equal(sourceState.closeCalls, 1);
  assert.equal(h.recorder.getDiagnostics().levelRunning, true);
  assert.equal(h.streams[0].track.stopped, true);
  await resolvePending(h, jsonResponse({ text: "unlocked words" }));
});

test("a pause shorter than the silence window and noise around the threshold do not stop", async () => {
  const scheduler = makeClockScheduler();
  const calibrationEnd = AUTO_STOP_CALIBRATION_MS + AUTO_STOP_SAMPLE_MS;
  const loud = AUTO_STOP_SPEECH_LEVEL * 10;
  const levels = makeScriptedLevelSource((ms) => {
    if (ms <= calibrationEnd) return 0;
    if (ms <= 1000) return loud;
    if (ms >= 2500 && ms <= 2900) return loud;
    return 0;
  });
  const h = buildHarness({ scheduler, levelSource: levels.factory });
  await startRecording(h);

  scheduler.advance(4800);
  assert.equal(
    h.recorder.getState().status,
    RECORDER_STATES.RECORDING,
    "a 1.5 s pause must not stop the recording",
  );
  scheduler.advance(200);
  assert.equal(
    h.recorder.getState().status,
    RECORDER_STATES.TRANSCRIBING,
    "2 s after the last speech stops the recording",
  );
  assert.equal(h.fetchCalls.length, 1);
  await resolvePending(h, jsonResponse({ text: "resumed" }));
  await flushMicrotasks();

  const hoverScheduler = makeClockScheduler();
  const floor = AUTO_STOP_SPEECH_LEVEL * 2;
  const threshold = Math.max(
    AUTO_STOP_SPEECH_LEVEL,
    floor * AUTO_STOP_NOISE_FACTOR,
  );
  const above = threshold * 1.2;
  const below = threshold * 0.8;
  const hoverLevels = makeScriptedLevelSource((ms, call) => {
    if (ms <= calibrationEnd) return floor;
    if (ms <= 1000) return threshold * 3;
    return call % 2 === 0 ? above : below;
  });
  const hover = buildHarness({
    scheduler: hoverScheduler,
    levelSource: hoverLevels.factory,
  });
  const hoverRec = await startRecording(hover);
  hoverRec.emitChunk("hover");
  hoverScheduler.advance(8000);
  assert.equal(
    hover.recorder.getState().status,
    RECORDER_STATES.RECORDING,
    "noise hovering around the threshold must not stop the recording",
  );
  assert.equal(hover.fetchCalls.length, 0);
  await hover.recorder.cancel();
  assert.equal(hoverLevels.state.closeCalls, 1);
});

test("cancel during recording with auto-stop active stores and uploads nothing", async () => {
  const scheduler = makeClockScheduler();
  const calibrationEnd = AUTO_STOP_CALIBRATION_MS + AUTO_STOP_SAMPLE_MS;
  const levels = makeScriptedLevelSource((ms) =>
    ms <= calibrationEnd ? 0 : AUTO_STOP_SPEECH_LEVEL * 10,
  );
  const audioStore = makeFakeAudioStore(scheduler);
  const h = buildHarness({
    scheduler,
    levelSource: levels.factory,
    audioStore,
    initialValue: "keep me",
  });
  const rec = await startRecording(h);
  scheduler.advance(1000);
  assert.equal(h.recorder.getState().status, RECORDER_STATES.RECORDING);
  rec.emitChunk("ignored");

  const state = await h.recorder.cancel();
  assert.equal(state.status, RECORDER_STATES.IDLE);
  assert.equal(state.message, "");
  assert.equal(h.fetchCalls.length, 0);
  assert.equal(audioStore.state.putCalls, 0);
  assert.equal(h.textareaRef.current.value, "keep me");
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.streams[0].track.stopped, true);
  assert.equal(countRecordingEvents(h, RECORDING_END_EVENT), 1);

  const samplesAfterCancel = levels.state.sampleCalls;
  scheduler.advance(10_000);
  assert.equal(levels.state.sampleCalls, samplesAfterCancel);
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.fetchCalls.length, 0);
  assert.equal(audioStore.state.putCalls, 0);
});

test("the 5-minute limit keeps its message and behaviour while auto-stop is watching", async () => {
  const scheduler = makeClockScheduler();
  const calibrationEnd = AUTO_STOP_CALIBRATION_MS + AUTO_STOP_SAMPLE_MS;
  const levels = makeScriptedLevelSource((ms) =>
    ms <= calibrationEnd ? 0 : AUTO_STOP_SPEECH_LEVEL * 10,
  );
  const h = buildHarness({
    scheduler,
    levelSource: levels.factory,
    initialValue: "before",
  });
  const rec = await startRecording(h);
  rec.emitChunk("one");

  scheduler.advance(RECORDING_MAX_MS - 1000);
  assert.equal(h.recorder.getState().status, RECORDER_STATES.RECORDING);
  scheduler.advance(1000);
  const state = h.recorder.getState();
  assert.equal(state.status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(state.limitReached, true);
  assert.equal(state.message, "Recording stopped at the 5-minute limit.");
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.streams[0].track.stopped, true);
  assert.equal(countRecordingEvents(h, RECORDING_END_EVENT), 1);
  assert.equal(h.fetchCalls.length, 1);

  const samplesAtLimit = levels.state.sampleCalls;
  scheduler.advance(5000);
  assert.equal(levels.state.sampleCalls, samplesAtLimit);
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(h.fetchCalls.length, 1);

  await resolvePending(h, jsonResponse({ text: "whole take" }));
  await flushMicrotasks();
  assert.equal(h.textareaRef.current.value, "before whole take");
  const finalState = h.recorder.getState();
  assert.match(finalState.message, /5-minute limit/);
  assert.match(finalState.message, /Transcription added/);
  assert.doesNotMatch(finalState.message, /stopped speaking/);
});

test("leaving the page during recording closes the level source and releases the microphone", async () => {
  const scheduler = makeClockScheduler();
  const levels = makeScriptedLevelSource(() => 0.1);
  const h = buildHarness({ scheduler, levelSource: levels.factory });
  const rec = await startRecording(h);
  rec.emitChunk("unsent");
  scheduler.advance(1000);

  h.recorder.dispose();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.IDLE);
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.streams[0].track.stopped, true);
  assert.equal(countRecordingEvents(h, RECORDING_END_EVENT), 1);
  assert.equal(h.fetchCalls.length, 0);

  const samplesAtDispose = levels.state.sampleCalls;
  scheduler.advance(10_000);
  assert.equal(levels.state.sampleCalls, samplesAtDispose);
  assert.equal(levels.state.closeCalls, 1);
  assert.equal(h.fetchCalls.length, 0);
});

test("a missing, failing or throwing level source does not stop recording or manual Stop", async () => {
  const throwing = buildHarness({
    levelSource: () => {
      throw new Error("no analyser");
    },
  });
  await startRecording(throwing);
  throwing.scheduler.advance(10_000);
  assert.equal(throwing.recorder.getState().status, RECORDER_STATES.RECORDING);
  const stopThrowing = throwing.recorder.stop();
  assert.equal(throwing.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  await resolvePending(throwing, jsonResponse({ text: "first" }));
  await stopThrowing;
  assert.equal(throwing.textareaRef.current.value, "first");

  const absent = buildHarness({ levelSource: () => null });
  await startRecording(absent);
  absent.scheduler.advance(10_000);
  assert.equal(absent.recorder.getState().status, RECORDER_STATES.RECORDING);
  const stopAbsent = absent.recorder.stop();
  await resolvePending(absent, jsonResponse({ text: "second" }));
  await stopAbsent;
  assert.equal(absent.textareaRef.current.value, "second");

  let closeCalls = 0;
  const broken = buildHarness({
    levelSource: () => ({
      sample() {
        throw new Error("analyser gone");
      },
      close() {
        closeCalls += 1;
      },
    }),
  });
  await startRecording(broken);
  broken.scheduler.advance(10_000);
  assert.equal(
    broken.recorder.getState().status,
    RECORDER_STATES.RECORDING,
    "a throwing sample reads as silence",
  );
  const stopBroken = broken.recorder.stop();
  assert.equal(closeCalls, 1);
  await resolvePending(broken, jsonResponse({ text: "third" }));
  await stopBroken;
  assert.equal(broken.textareaRef.current.value, "third");
});

test("an auto-stopped recording that fails is kept and retried like a manual stop", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const calibrationEnd = AUTO_STOP_CALIBRATION_MS + AUTO_STOP_SAMPLE_MS;
  const loud = AUTO_STOP_SPEECH_LEVEL * 10;
  const levels = makeScriptedLevelSource((ms) => {
    if (ms <= calibrationEnd) return 0;
    if (ms <= 1000) return loud;
    return 0;
  });
  const h = buildHarness({
    scheduler,
    audioStore,
    levelSource: levels.factory,
    initialValue: "box",
  });
  const rec = await startRecording(h);
  rec.emitChunk("take");

  scheduler.advance(3100);
  await flushMicrotasks();
  assert.equal(h.recorder.getState().status, RECORDER_STATES.TRANSCRIBING);
  assert.equal(audioStore.state.putCalls, 1);
  assert.equal(audioStore.count(), 1);
  assert.equal(h.fetchCalls.length, 1);

  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await flushMicrotasks();
  const failed = h.recorder.getState();
  assert.equal(failed.status, RECORDER_STATES.MESSAGE_SHOWN);
  assert.equal(failed.error, "failed");
  assert.equal(failed.canRetry, true);
  assert.match(failed.message, /stopped speaking/);
  assert.match(failed.message, /Transcription failed/);
  assert.equal(h.textareaRef.current.value, "box");
  assert.equal(audioStore.count(), 1, "the auto-stopped recording stays kept");

  const retrying = h.recorder.retry();
  await flushMicrotasks();
  assert.equal(h.fetchCalls.length, 2);
  assert.deepEqual(h.fetchCalls[1].options.body.parts, ["take"]);
  await resolvePending(h, jsonResponse({ text: "retried words" }));
  await retrying;
  assert.equal(h.textareaRef.current.value, "box retried words");
  assert.equal(audioStore.count(), 0);
});

function makeFakeComposerForm(onSubmit) {
  return {
    submitCalls: 0,
    requestSubmit() {
      this.submitCalls += 1;
      if (typeof onSubmit === "function") onSubmit();
    },
  };
}

function makePrefHandle(initial) {
  const state = { "auto-send": !!initial };
  return {
    state,
    getPref(name) {
      return !!state[name];
    },
    set(name, value) {
      state[name] = !!value;
    },
  };
}

function makeFakeLocalStorage(initial = {}) {
  const entries = new Map(Object.entries(initial));
  return {
    getItem(key) {
      return entries.has(key) ? entries.get(key) : null;
    },
    setItem(key, value) {
      entries.set(key, String(value));
    },
    removeItem(key) {
      entries.delete(key);
    },
  };
}

test("auto-send is off on first visit and a transcription sends nothing", async () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  delete globalThis.localStorage;
  try {
    const submitted = [];
    const h = buildHarness({
      initialValue: "abc",
      composerForm: {
        submitCalls: 0,
        requestSubmit() {
          this.submitCalls += 1;
          submitted.push(true);
        },
      },
    });
    const rec = await startRecording(h);
    rec.emitChunk("audio");
    const stopping = h.recorder.stop();
    await resolvePending(h, jsonResponse({ text: "def" }));
    await stopping;
    assert.equal(h.textareaRef.current.value, "abc def");
    assert.equal(submitted.length, 0, "a first visit must not send");
    assert.equal(h.composerForm.submitCalls, 0);
  } finally {
    if (previous) Object.defineProperty(globalThis, "localStorage", previous);
    else delete globalThis.localStorage;
  }
});

test("auto-send on submits the whole box exactly once", async () => {
  const pref = makePrefHandle(true);
  const submittedValues = [];
  let textareaRef = null;
  const composerForm = {
    submitCalls: 0,
    requestSubmit() {
      this.submitCalls += 1;
      submittedValues.push(textareaRef.current.value);
    },
  };
  const h = buildHarness({
    initialValue: "abc",
    composerForm,
    getPref: pref.getPref,
  });
  textareaRef = h.textareaRef;
  const rec = await startRecording(h);
  rec.emitChunk("audio");
  const stopping = h.recorder.stop();
  await resolvePending(h, jsonResponse({ text: "def" }));
  await stopping;
  assert.equal(h.textareaRef.current.value, "abc def");
  assert.equal(composerForm.submitCalls, 1, "exactly one submit");
  assert.deepEqual(submittedValues, ["abc def"]);
  assert.equal(h.fetchCalls.some((c) => c.url.includes("/turns")), false);
});

test("the auto-send value when the text arrives decides whether to submit", async () => {
  const turnedOff = makePrefHandle(false);
  const offComposer = makeFakeComposerForm();
  const off = buildHarness({
    initialValue: "box",
    composerForm: offComposer,
    getPref: turnedOff.getPref,
  });
  const offRec = await startRecording(off);
  offRec.emitChunk("audio");
  const offStopping = off.recorder.stop();
  turnedOff.set("auto-send", true);
  await resolvePending(off, jsonResponse({ text: "words" }));
  await offStopping;
  assert.equal(offComposer.submitCalls, 1, "on at arrival submits");

  const turnedOn = makePrefHandle(true);
  const onComposer = makeFakeComposerForm();
  const on = buildHarness({
    initialValue: "box",
    composerForm: onComposer,
    getPref: turnedOn.getPref,
  });
  const onRec = await startRecording(on);
  onRec.emitChunk("audio");
  const onStopping = on.recorder.stop();
  turnedOn.set("auto-send", false);
  await resolvePending(on, jsonResponse({ text: "words" }));
  await onStopping;
  assert.equal(onComposer.submitCalls, 0, "off at arrival sends nothing");
  assert.equal(on.textareaRef.current.value, "box words");
});

test("with auto-send on, failure, no speech, timeout, late answer and cancel send nothing", async () => {
  {
    const pref = makePrefHandle(true);
    const composerForm = makeFakeComposerForm();
    const h = buildHarness({ composerForm, getPref: pref.getPref });
    const rec = await startRecording(h);
    rec.emitChunk("audio");
    const stopping = h.recorder.stop();
    await flushMicrotasks();
    await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
    await stopping;
    assert.equal(composerForm.submitCalls, 0, "failure must not submit");
  }
  {
    const pref = makePrefHandle(true);
    const composerForm = makeFakeComposerForm();
    const h = buildHarness({ composerForm, getPref: pref.getPref });
    const rec = await startRecording(h);
    rec.emitChunk("audio");
    const stopping = h.recorder.stop();
    await flushMicrotasks();
    await resolvePending(h, jsonResponse({ text: "  " }));
    await stopping;
    assert.equal(composerForm.submitCalls, 0, "no speech must not submit");
  }
  {
    const scheduler = makeClockScheduler();
    const pref = makePrefHandle(true);
    const composerForm = makeFakeComposerForm();
    const h = buildHarness({ scheduler, composerForm, getPref: pref.getPref });
    const rec = await startRecording(h);
    rec.emitChunk("audio");
    const stopping = h.recorder.stop();
    await flushMicrotasks();
    scheduler.advance(TRANSCRIPTION_TIMEOUT_MS);
    await flushMicrotasks();
    await resolvePending(h, jsonResponse({ text: "late" }));
    await stopping;
    assert.equal(composerForm.submitCalls, 0, "timeout and late answer must not submit");
    assert.equal(h.textareaRef.current.value, "");
  }
  {
    const pref = makePrefHandle(true);
    const composerForm = makeFakeComposerForm();
    const h = buildHarness({ composerForm, getPref: pref.getPref });
    await startRecording(h);
    await h.recorder.cancel();
    assert.equal(composerForm.submitCalls, 0, "cancel must not submit");
  }
  {
    const scheduler = makeClockScheduler();
    const audioStore = makeFakeAudioStore(scheduler);
    const pref = makePrefHandle(true);
    const composerForm = makeFakeComposerForm();
    const h = buildHarness({
      scheduler,
      audioStore,
      composerForm,
      getPref: pref.getPref,
    });
    const rec = await startRecording(h);
    rec.emitChunk("audio");
    const stopping = h.recorder.stop();
    await flushMicrotasks();
    await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
    await stopping;
    assert.equal(h.recorder.getState().canRetry, true);
    await h.recorder.discard();
    assert.equal(composerForm.submitCalls, 0, "discard must not submit");
  }
});

test("auto-send on retry of a kept recording submits once", async () => {
  const scheduler = makeClockScheduler();
  const audioStore = makeFakeAudioStore(scheduler);
  const pref = makePrefHandle(true);
  const submitted = [];
  const h = buildHarness({
    scheduler,
    audioStore,
    initialValue: "box",
    getPref: pref.getPref,
    composerForm: makeFakeComposerForm(),
  });
  h.composerForm.requestSubmit = function requestSubmit() {
    this.submitCalls += 1;
    submitted.push(h.textareaRef.current.value);
  };
  const rec = await startRecording(h);
  rec.emitChunk("audio");
  const stopping = h.recorder.stop();
  await flushMicrotasks();
  await resolvePending(h, jsonResponse({ error: "busy" }, { ok: false, status: 502 }));
  await stopping;
  assert.equal(h.composerForm.submitCalls, 0);

  const retrying = h.recorder.retry();
  await flushMicrotasks();
  await resolvePending(h, jsonResponse({ text: "again" }));
  await retrying;
  assert.equal(h.composerForm.submitCalls, 1);
  assert.deepEqual(submitted, ["box again"]);
});

test("the auto-send preference persists across reload, other sessions and blocked storage", async () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  try {
    const store = makeFakeLocalStorage();
    globalThis.localStorage = store;
    const first = await import("./voice_prefs.js?page=first");
    assert.equal(first.getPref("auto-send"), false);
    assert.equal(first.getPref("read replies aloud"), false, "missing pref is off");
    first.setPref("auto-send", true);
    assert.equal(store.getItem("auto-send"), "true");

    const reloaded = await import("./voice_prefs.js?page=reload");
    assert.equal(reloaded.getPref("auto-send"), true);
    const otherSession = await import("./voice_prefs.js?page=other");
    assert.equal(otherSession.getPref("auto-send"), true);
    reloaded.setPref("auto-send", false);
    const afterOff = await import("./voice_prefs.js?page=after-off");
    assert.equal(afterOff.getPref("auto-send"), false);

    globalThis.localStorage = {
      getItem() {
        throw new Error("blocked");
      },
      setItem() {
        throw new Error("blocked");
      },
    };
    const blockedPage = await import("./voice_prefs.js?page=blocked");
    assert.equal(blockedPage.getPref("auto-send"), false);
    blockedPage.setPref("auto-send", true);
    assert.equal(blockedPage.getPref("auto-send"), true, "works for the page's life");
    const blockedReload = await import("./voice_prefs.js?page=blocked-reload");
    assert.equal(blockedReload.getPref("auto-send"), false, "starts off again");

    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get() {
        throw new Error("blocked");
      },
    });
    const denied = await import("./voice_prefs.js?page=denied");
    assert.equal(denied.getPref("auto-send"), false);
    denied.setPref("auto-send", true);
    assert.equal(denied.getPref("auto-send"), true);
  } finally {
    if (previous) Object.defineProperty(globalThis, "localStorage", previous);
    else delete globalThis.localStorage;
  }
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
