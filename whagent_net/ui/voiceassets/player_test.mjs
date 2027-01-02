import assert from "node:assert/strict";

import {
  PLAYER_STATES,
  PLAYBACK_OUTCOMES,
  RECORDING_END_EVENT,
  RECORDING_START_EVENT,
  REPLY_PLAY_SELECTOR,
  createPlayer,
} from "./player.js";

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

function makeFakeDocument() {
  const listeners = new Map();
  return {
    activeElement: null,
    buttons: [],
    statusEl: { textContent: "" },
    querySelector(selector) {
      if (selector === "[data-reply-player-message]") return this.statusEl;
      return null;
    },
    querySelectorAll(selector) {
      if (selector === REPLY_PLAY_SELECTOR) return this.buttons;
      return [];
    },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      const set = listeners.get(type);
      if (set) set.delete(fn);
    },
    dispatch(type, event = {}) {
      const payload = { type, ...event };
      const set = listeners.get(type);
      if (set) {
        for (const fn of [...set]) fn(payload);
      }
      return payload;
    },
    emitEvent(name) {
      return this.dispatch(name, {});
    },
  };
}

function makeReplyButton(doc, eventId) {
  const attributes = { "data-reply-event-id": eventId };
  const labelEl = { textContent: "Read aloud" };
  return {
    eventId,
    disabled: false,
    focusCalls: 0,
    labelEl,
    getAttribute(name) {
      return Object.prototype.hasOwnProperty.call(attributes, name)
        ? attributes[name]
        : null;
    },
    setAttribute(name, value) {
      attributes[name] = String(value);
    },
    querySelector(selector) {
      if (selector === "[data-reply-label]") return labelEl;
      return null;
    },
    closest(selector) {
      if (selector === REPLY_PLAY_SELECTOR) return this;
      return null;
    },
    focus() {
      this.focusCalls += 1;
      doc.activeElement = this;
    },
  };
}

function clickButton(doc, button) {
  doc.dispatch("click", {
    target: button,
    preventDefault() {},
  });
}

function makeFakeAudio() {
  const listeners = new Map();
  const audio = {
    _src: "",
    srcHistory: [],
    pauseCalls: 0,
    playCalls: 0,
    loadCalls: 0,
    pauseCountAtPlay: [],
    get src() {
      return this._src;
    },
    set src(value) {
      this._src = value;
      if (value) this.srcHistory.push(value);
    },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      const set = listeners.get(type);
      if (set) set.delete(fn);
    },
    pause() {
      this.pauseCalls += 1;
    },
    removeAttribute(name) {
      if (name === "src") this._src = "";
    },
    load() {
      this.loadCalls += 1;
    },
    play() {
      this.playCalls += 1;
      this.pauseCountAtPlay.push(this.pauseCalls);
      return Promise.resolve();
    },
    emit(type) {
      const set = listeners.get(type);
      if (set) {
        for (const fn of [...set]) fn({ type });
      }
    },
  };
  return audio;
}

function speechResponse({
  nextOffset,
  done,
  contentType = "audio/mpeg",
  body = "audio-bytes",
  ok = true,
  status = 200,
  url = "",
} = {}) {
  return {
    ok,
    status,
    url,
    headers: {
      get(name) {
        const lower = String(name).toLowerCase();
        if (lower === "content-type") return contentType;
        if (lower === "x-speech-next-offset") {
          return nextOffset === undefined ? null : String(nextOffset);
        }
        if (lower === "x-speech-done") {
          return done === undefined ? null : String(done);
        }
        return null;
      },
    },
    async blob() {
      return { fakeBlob: body, type: contentType };
    },
  };
}

function buildPlayerHarness(options = {}) {
  const doc = options.document || makeFakeDocument();
  const audio = options.audio || makeFakeAudio();
  const eventIds = options.eventIds || ["e1"];
  doc.buttons = eventIds.map((eventId) => makeReplyButton(doc, eventId));

  const calls = [];
  const createdUrls = [];
  const revokedUrls = [];
  const controllers = [];
  let urlSeq = 0;

  function fetchFn(url, init) {
    const pending = deferred();
    const call = {
      url,
      init,
      pending,
      resolve(response) {
        pending.resolve(response);
      },
      reject(error) {
        pending.reject(error);
      },
    };
    calls.push(call);
    return pending.promise;
  }

  class FakeAbortController {
    constructor() {
      this.signal = { aborted: false };
      controllers.push(this);
    }

    abort() {
      this.signal.aborted = true;
    }
  }

  const player = createPlayer({
    audio,
    sessionId: options.sessionId || "sess-1",
    document: doc,
    fetch: fetchFn,
    clock: () => 1_000_000,
    AbortController: FakeAbortController,
    createObjectURL() {
      urlSeq += 1;
      const url = `blob:reply-part-${urlSeq}`;
      createdUrls.push(url);
      return url;
    },
    revokeObjectURL(url) {
      revokedUrls.push(url);
    },
  });

  const outcomes = [];
  player.onOutcome((event) => outcomes.push(event));

  return {
    player,
    doc,
    audio,
    calls,
    createdUrls,
    revokedUrls,
    controllers,
    outcomes,
    buttons: doc.buttons,
  };
}

test("three parts play in order from one press and only one part is requested ahead", async () => {
  const h = buildPlayerHarness({ eventIds: ["e-reply"] });
  const button = h.buttons[0];

  clickButton(h.doc, button);
  assert.equal(h.calls.length, 1, "pressing play requests the first part");
  assert.equal(h.calls[0].url, "/sessions/sess-1/replies/e-reply/speech");
  assert.equal(h.calls[0].init.method, "POST");
  assert.equal(h.calls[0].init.headers["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(h.calls[0].init.body), { offset: 0 });
  assert.equal(h.player.getState(), PLAYER_STATES.LOADING);

  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();

  assert.equal(
    h.audio.playCalls,
    1,
    "playback starts as soon as only the first part has arrived",
  );
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(h.audio.srcHistory.length, 1);
  assert.equal(h.createdUrls.length, 1);
  assert.equal(h.calls.length, 2, "the next part is requested while part one plays");
  assert.deepEqual(JSON.parse(h.calls[1].init.body), { offset: 10 });

  h.calls[1].resolve(speechResponse({ nextOffset: 20, done: false }));
  await flushMicrotasks();

  assert.equal(h.calls.length, 2, "a buffered part does not request a third ahead");
  assert.equal(h.audio.playCalls, 1);
  assert.equal(h.audio.srcHistory.length, 1);

  h.audio.emit("ended");
  assert.equal(h.audio.playCalls, 2, "part two starts when part one ends");
  assert.equal(h.audio.srcHistory.length, 2);
  assert.equal(h.revokedUrls.includes(h.createdUrls[0]), true);
  assert.equal(h.calls.length, 3, "part three is requested while part two plays");
  assert.deepEqual(JSON.parse(h.calls[2].init.body), { offset: 20 });

  h.calls[2].resolve(speechResponse({ nextOffset: 30, done: true }));
  await flushMicrotasks();
  assert.equal(h.calls.length, 3, "a done part requests nothing further");

  h.audio.emit("ended");
  assert.equal(h.audio.playCalls, 3, "part three starts when part two ends");
  assert.equal(h.audio.srcHistory.length, 3);
  assert.equal(h.calls.length, 3);

  h.audio.emit("ended");
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.deepEqual(h.outcomes, [
    { eventId: "e-reply", outcome: PLAYBACK_OUTCOMES.FINISHED },
  ]);
  assert.ok(h.audio.pauseCalls >= 1, "ending pauses and resets the one audio element");
  assert.equal(button.getAttribute("aria-label"), "Read this reply aloud");
  assert.equal(button.labelEl.textContent, "Read aloud");
  assert.deepEqual(h.revokedUrls, h.createdUrls);
});

test("stop during part 1 of 5 makes at most two requests and none after a late answer", async () => {
  const h = buildPlayerHarness({ eventIds: ["e-long"] });
  const button = h.buttons[0];

  clickButton(h.doc, button);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();

  assert.equal(h.calls.length, 2);
  assert.equal(h.audio.playCalls, 1);
  assert.equal(h.controllers.length, 2);
  assert.equal(h.controllers[1].signal.aborted, false);

  clickButton(h.doc, button);
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.deepEqual(h.outcomes, [
    { eventId: "e-long", outcome: PLAYBACK_OUTCOMES.STOPPED },
  ]);
  assert.equal(h.controllers[1].signal.aborted, true);
  assert.ok(h.audio.pauseCalls >= 1);
  assert.equal(h.revokedUrls.includes(h.createdUrls[0]), true);

  h.calls[1].resolve(speechResponse({ nextOffset: 20, done: false }));
  await flushMicrotasks();

  assert.equal(h.calls.length, 2, "a late answer must not request another part");
  assert.equal(h.audio.srcHistory.length, 1, "a late answer must not start playing");
  assert.equal(h.audio.playCalls, 1);
  assert.deepEqual(h.outcomes, [
    { eventId: "e-long", outcome: PLAYBACK_OUTCOMES.STOPPED },
  ]);
});

test("starting reply B while A plays stops A and the two never sound together", async () => {
  const h = buildPlayerHarness({ eventIds: ["a", "b"] });
  const buttonA = h.buttons[0];
  const buttonB = h.buttons[1];

  clickButton(h.doc, buttonA);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();
  assert.equal(h.audio.playCalls, 1);
  assert.equal(h.audio.pauseCountAtPlay[0], 0);
  assert.equal(h.calls.length, 2);

  clickButton(h.doc, buttonB);
  assert.deepEqual(h.outcomes, [
    { eventId: "a", outcome: PLAYBACK_OUTCOMES.STOPPED },
  ]);
  assert.equal(h.controllers[1].signal.aborted, true);
  assert.equal(h.player.getActiveEventId(), "b");
  assert.equal(h.player.getState(), PLAYER_STATES.LOADING);
  assert.equal(h.calls.length, 3);
  assert.equal(h.calls[2].url, "/sessions/sess-1/replies/b/speech");
  assert.ok(
    h.audio.pauseCalls >= 1,
    "the shared audio element is silenced before B can start",
  );

  h.calls[1].resolve(speechResponse({ nextOffset: 20, done: false }));
  h.calls[2].resolve(speechResponse({ nextOffset: 30, done: true }));
  await flushMicrotasks();

  assert.equal(h.audio.playCalls, 2, "only B starts after A was stopped");
  assert.ok(
    h.audio.pauseCountAtPlay[1] >= 1,
    "A's element was paused before B played",
  );
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(h.calls.length, 3, "A's late answer was ignored");
  assert.equal(h.audio.src, h.createdUrls[h.createdUrls.length - 1]);
});

test("starting a recording stops playback and play controls wait for recording end", async () => {
  const h = buildPlayerHarness({ eventIds: ["e1"] });
  const button = h.buttons[0];

  clickButton(h.doc, button);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: true }));
  await flushMicrotasks();
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);

  h.doc.emitEvent(RECORDING_START_EVENT);
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.deepEqual(h.outcomes, [
    { eventId: "e1", outcome: PLAYBACK_OUTCOMES.STOPPED },
  ]);
  assert.ok(h.audio.pauseCalls >= 1);
  assert.equal(button.disabled, true);

  clickButton(h.doc, button);
  assert.equal(h.calls.length, 1, "a disabled control cannot start playback while recording");

  h.doc.emitEvent(RECORDING_END_EVENT);
  assert.equal(button.disabled, false);

  clickButton(h.doc, button);
  assert.equal(h.calls.length, 2);
  assert.equal(h.player.getActiveEventId(), "e1");
});

test("replacing transcript controls during playback keeps audio and restores Stop and focus", async () => {
  const h = buildPlayerHarness({ eventIds: ["e1"] });
  const oldButton = h.buttons[0];

  clickButton(h.doc, oldButton);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();

  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(oldButton.getAttribute("aria-label"), "Stop reading");
  assert.equal(oldButton.labelEl.textContent, "Stop reading");

  h.doc.dispatch("focusin", { target: oldButton });
  const pauseCalls = h.audio.pauseCalls;
  const playCalls = h.audio.playCalls;
  const srcHistoryLength = h.audio.srcHistory.length;

  h.doc.dispatch("focusout", { target: oldButton, relatedTarget: null });
  const newButton = makeReplyButton(h.doc, "e1");
  h.doc.buttons = [newButton];
  h.doc.dispatch("htmx:afterSwap", {});
  h.doc.dispatch("htmx:after:swap", {});

  assert.equal(
    h.audio.pauseCalls,
    pauseCalls,
    "replacing transcript controls must not pause the audio element",
  );
  assert.equal(
    h.audio.playCalls,
    playCalls,
    "replacing transcript controls must not restart playback",
  );
  assert.equal(h.audio.srcHistory.length, srcHistoryLength);
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(newButton.getAttribute("aria-label"), "Stop reading");
  assert.equal(newButton.getAttribute("aria-pressed"), "true");
  assert.equal(newButton.labelEl.textContent, "Stop reading");
  assert.equal(newButton.focusCalls, 1);
  assert.equal(h.doc.activeElement, newButton);

  clickButton(h.doc, newButton);
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.equal(h.outcomes[h.outcomes.length - 1].outcome, PLAYBACK_OUTCOMES.STOPPED);
});

test("a failed request, media error, and sign-in redirect return the control to idle", async () => {
  const failedRequest = buildPlayerHarness({ eventIds: ["e-fail"] });
  clickButton(failedRequest.doc, failedRequest.buttons[0]);
  failedRequest.calls[0].resolve(speechResponse({ ok: false, status: 503 }));
  await flushMicrotasks();
  assert.equal(failedRequest.player.getState(), PLAYER_STATES.IDLE);
  assert.equal(failedRequest.player.getMessage(), "Could not be read aloud.");
  assert.deepEqual(failedRequest.outcomes, [
    { eventId: "e-fail", outcome: PLAYBACK_OUTCOMES.FAILED },
  ]);
  assert.equal(
    failedRequest.buttons[0].getAttribute("aria-label"),
    "Read this reply aloud",
  );

  const rejectedRequest = buildPlayerHarness({ eventIds: ["e-net"] });
  clickButton(rejectedRequest.doc, rejectedRequest.buttons[0]);
  rejectedRequest.calls[0].reject(new Error("network down"));
  await flushMicrotasks();
  assert.equal(rejectedRequest.player.getState(), PLAYER_STATES.IDLE);
  assert.equal(rejectedRequest.player.getMessage(), "Could not be read aloud.");
  assert.equal(rejectedRequest.outcomes[0].outcome, PLAYBACK_OUTCOMES.FAILED);

  const signIn = buildPlayerHarness({ eventIds: ["e-signin"] });
  clickButton(signIn.doc, signIn.buttons[0]);
  signIn.calls[0].resolve(
    speechResponse({
      ok: true,
      status: 200,
      contentType: "text/html; charset=utf-8",
      body: "<html>sign in</html>",
    }),
  );
  await flushMicrotasks();
  assert.equal(signIn.player.getState(), PLAYER_STATES.IDLE);
  assert.match(signIn.player.getMessage(), /sign in/i);
  assert.equal(signIn.outcomes[0].outcome, PLAYBACK_OUTCOMES.FAILED);

  const mediaError = buildPlayerHarness({ eventIds: ["e-media"] });
  clickButton(mediaError.doc, mediaError.buttons[0]);
  mediaError.calls[0].resolve(speechResponse({ nextOffset: 5, done: true }));
  await flushMicrotasks();
  assert.equal(mediaError.player.getState(), PLAYER_STATES.PLAYING);
  mediaError.audio.emit("error");
  assert.equal(mediaError.player.getState(), PLAYER_STATES.IDLE);
  assert.equal(mediaError.player.getMessage(), "Could not be read aloud.");
  assert.equal(mediaError.outcomes[0].outcome, PLAYBACK_OUTCOMES.FAILED);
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
  console.error(`${failed} of ${tests.length} player tests failed`);
  process.exit(1);
}
console.log(`all ${tests.length} player tests passed`);
