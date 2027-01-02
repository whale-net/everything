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

function selectorMatches(element, selector) {
  const match = /^\[([^\]]+)\]$/.exec(selector);
  if (!match) return false;
  return element.hasAttribute(match[1]);
}

class FakeElement {
  constructor(doc, tagName, attributes = {}) {
    this.ownerDocument = doc;
    this.tagName = tagName;
    this.attributes = { ...attributes };
    this.children = [];
    this.parentNode = null;
    this._textContent = "";
    this.hidden = Object.prototype.hasOwnProperty.call(attributes, "hidden");
    this.disabled = false;
    this.focusCalls = 0;
  }

  get textContent() {
    if (this.children.length === 0) return this._textContent;
    return this._textContent + this.children.map((child) => child.textContent).join("");
  }

  set textContent(value) {
    this._textContent = String(value);
    this.children = [];
  }

  get nextSibling() {
    if (!this.parentNode) return null;
    const index = this.parentNode.children.indexOf(this);
    if (index < 0) return null;
    return this.parentNode.children[index + 1] || null;
  }

  getAttribute(name) {
    return Object.prototype.hasOwnProperty.call(this.attributes, name)
      ? this.attributes[name]
      : null;
  }

  hasAttribute(name) {
    return Object.prototype.hasOwnProperty.call(this.attributes, name);
  }

  setAttribute(name, value) {
    this.attributes[name] = String(value);
    if (name === "hidden") this.hidden = true;
  }

  removeAttribute(name) {
    delete this.attributes[name];
  }

  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.children.push(child);
    return child;
  }

  insertBefore(child, reference) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    if (!reference) {
      this.children.push(child);
      return child;
    }
    const index = this.children.indexOf(reference);
    if (index < 0) this.children.push(child);
    else this.children.splice(index, 0, child);
    return child;
  }

  removeChild(child) {
    const index = this.children.indexOf(child);
    if (index >= 0) this.children.splice(index, 1);
    child.parentNode = null;
    return child;
  }

  matches(selector) {
    return selectorMatches(this, selector);
  }

  closest(selector) {
    let current = this;
    while (current) {
      if (current.matches(selector)) return current;
      current = current.parentNode;
    }
    return null;
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }

  querySelectorAll(selector) {
    const out = [];
    const walk = (node) => {
      for (const child of node.children) {
        if (child.matches(selector)) out.push(child);
        walk(child);
      }
    };
    walk(this);
    return out;
  }

  cloneNode(deep) {
    const clone = new FakeElement(this.ownerDocument, this.tagName, this.attributes);
    clone._textContent = this._textContent;
    clone.hidden = this.hidden;
    clone.disabled = this.disabled;
    if (deep) {
      for (const child of this.children) clone.appendChild(child.cloneNode(true));
    }
    return clone;
  }

  addEventListener() {}

  removeEventListener() {}

  focus() {
    this.focusCalls += 1;
    if (this.ownerDocument) this.ownerDocument.activeElement = this;
  }
}

function makeReplyFailureTemplate(doc) {
  const content = new FakeElement(doc, "template-content");
  const root = new FakeElement(doc, "span", {
    "data-reply-failure": "",
    role: "alert",
  });
  const messageEl = new FakeElement(doc, "span", {
    "data-reply-failure-message": "",
  });
  messageEl.textContent = "Could not be read aloud";
  const detailEl = new FakeElement(doc, "span", {
    "data-reply-failure-detail": "",
  });
  detailEl.hidden = true;
  const retryEl = new FakeElement(doc, "button", {
    type: "button",
    "data-reply-retry": "",
  });
  retryEl.textContent = "Retry";
  root.appendChild(messageEl);
  root.appendChild(detailEl);
  root.appendChild(retryEl);
  content.appendChild(root);
  return { content };
}

function makeFakeDocument() {
  const listeners = new Map();
  const doc = {
    activeElement: null,
    buttons: [],
    statusEl: { textContent: "" },
    failureTemplate: null,
    querySelector(selector) {
      if (selector === "[data-reply-player-message]") return this.statusEl;
      if (selector === "[data-reply-failure-template]") {
        return this.failureTemplate;
      }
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
  doc.failureTemplate = makeReplyFailureTemplate(doc);
  return doc;
}

function makeReplyButton(doc, eventId) {
  const container = new FakeElement(doc, "div");
  const button = new FakeElement(doc, "button", {
    "data-reply-play": "",
    "data-reply-event-id": eventId,
    "aria-label": "Read this reply aloud",
    title: "Read this reply aloud",
  });
  const labelEl = new FakeElement(doc, "span", { "data-reply-label": "" });
  labelEl.textContent = "Read aloud";
  button.appendChild(labelEl);
  container.appendChild(button);
  button.eventId = eventId;
  Object.defineProperty(button, "labelEl", {
    get() {
      return button.querySelector("[data-reply-label]");
    },
  });
  return button;
}

function failureNodeFor(button) {
  if (!button || !button.parentNode) return null;
  return (
    button.parentNode.children.find(
      (child) => child !== button && child.hasAttribute("data-reply-failure"),
    ) || null
  );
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
  errorDetail,
} = {}) {
  const response = {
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
  if (errorDetail !== undefined) {
    response.json = async () => ({ error: errorDetail });
  }
  return response;
}

function makeFakeTimers() {
  let now = 0;
  let nextId = 1;
  const timers = new Map();
  return {
    setTimeout(fn, ms) {
      const id = nextId++;
      timers.set(id, { at: now + Math.max(0, Number(ms) || 0), fn });
      return id;
    },
    clearTimeout(id) {
      timers.delete(id);
    },
    advance(ms) {
      const target = now + ms;
      for (;;) {
        let foundId = null;
        let found = null;
        for (const [id, timer] of timers) {
          if (timer.at > target) continue;
          if (!found || timer.at < found.at) {
            foundId = id;
            found = timer;
          }
        }
        if (!found) break;
        timers.delete(foundId);
        now = found.at;
        found.fn();
      }
      now = target;
    },
    get now() {
      return now;
    },
    pending() {
      return timers.size;
    },
  };
}

function buildPlayerHarness(options = {}) {
  const doc = options.document || makeFakeDocument();
  const audio = options.audio || makeFakeAudio();
  const timers = options.timers || null;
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
    clock: () => (timers ? timers.now : 1_000_000),
    AbortController: FakeAbortController,
    ...(timers
      ? { setTimeout: timers.setTimeout, clearTimeout: timers.clearTimeout }
      : {}),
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
    timers,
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

test("an HTTP error shows the message and Retry only on that reply, with the route's sentence", async () => {
  const h = buildPlayerHarness({ eventIds: ["e-bad", "e-other"] });
  const button = h.buttons[0];
  const other = h.buttons[1];

  clickButton(h.doc, button);
  h.calls[0].resolve(
    speechResponse({
      ok: false,
      status: 503,
      errorDetail: "No provider meets this deployment's restriction.",
    }),
  );
  await flushMicrotasks();

  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.equal(h.player.getMessage(), "Could not be read aloud.");
  assert.deepEqual(h.outcomes, [
    { eventId: "e-bad", outcome: PLAYBACK_OUTCOMES.FAILED },
  ]);
  const node = failureNodeFor(button);
  assert.ok(node, "the failed reply shows a failure next to its play control");
  assert.equal(node.getAttribute("role"), "alert");
  assert.equal(
    node.querySelector("[data-reply-failure-message]").textContent,
    "Could not be read aloud",
  );
  const detail = node.querySelector("[data-reply-failure-detail]");
  assert.equal(detail.textContent, "No provider meets this deployment's restriction.");
  assert.equal(detail.hidden, false);
  const retry = node.querySelector("[data-reply-retry]");
  assert.ok(retry);
  assert.equal(retry.textContent, "Retry");
  assert.equal(failureNodeFor(other), null, "other replies are unaffected");
});

test("a network error and undecodable audio each show the message and Retry only on that reply", async () => {
  const network = buildPlayerHarness({ eventIds: ["e-net", "e-keep"] });
  clickButton(network.doc, network.buttons[0]);
  network.calls[0].reject(new Error("offline"));
  await flushMicrotasks();
  assert.equal(network.player.getMessage(), "Could not be read aloud.");
  assert.ok(failureNodeFor(network.buttons[0]));
  assert.equal(failureNodeFor(network.buttons[1]), null);
  assert.deepEqual(network.outcomes, [
    { eventId: "e-net", outcome: PLAYBACK_OUTCOMES.FAILED },
  ]);

  const decode = buildPlayerHarness({ eventIds: ["e-decode", "e-keep"] });
  clickButton(decode.doc, decode.buttons[0]);
  decode.calls[0].resolve(speechResponse({ nextOffset: 5, done: true }));
  await flushMicrotasks();
  assert.equal(decode.player.getState(), PLAYER_STATES.PLAYING);
  decode.audio.emit("error");
  assert.equal(decode.player.getState(), PLAYER_STATES.IDLE);
  assert.equal(decode.player.getMessage(), "Could not be read aloud.");
  const node = failureNodeFor(decode.buttons[0]);
  assert.ok(node);
  assert.equal(
    node.querySelector("[data-reply-failure-message]").textContent,
    "Could not be read aloud",
  );
  assert.ok(node.querySelector("[data-reply-retry]"));
  assert.equal(failureNodeFor(decode.buttons[1]), null);
  assert.deepEqual(decode.outcomes, [
    { eventId: "e-decode", outcome: PLAYBACK_OUTCOMES.FAILED },
  ]);
});

test("59 seconds without sound is not a failure and 60 seconds aborts, fails once, and ignores a late answer", async () => {
  const timers = makeFakeTimers();
  const h = buildPlayerHarness({ eventIds: ["e-timeout"], timers });
  const button = h.buttons[0];
  clickButton(h.doc, button);
  assert.equal(h.calls.length, 1);

  timers.advance(59_000);
  assert.equal(h.player.getState(), PLAYER_STATES.LOADING);
  assert.equal(h.player.getReplyFailure("e-timeout"), null);
  assert.equal(failureNodeFor(button), null);
  assert.equal(h.outcomes.length, 0, "59 seconds without sound is not a failure");
  assert.equal(h.controllers[0].signal.aborted, false);

  timers.advance(1_000);
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.equal(h.player.getMessage(), "Could not be read aloud.");
  assert.ok(failureNodeFor(button), "Retry is shown on the failed reply");
  assert.equal(h.controllers[0].signal.aborted, true, "the timeout aborts the request");
  assert.deepEqual(h.outcomes, [
    { eventId: "e-timeout", outcome: PLAYBACK_OUTCOMES.FAILED },
  ]);
  assert.deepEqual(h.player.getReplyFailure("e-timeout"), {
    detail: "",
    offset: 0,
  });

  const playCalls = h.audio.playCalls;
  const srcHistoryLength = h.audio.srcHistory.length;
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();

  assert.equal(h.calls.length, 1, "a late answer requests nothing more");
  assert.equal(h.audio.playCalls, playCalls, "a late answer plays nothing");
  assert.equal(h.audio.srcHistory.length, srcHistoryLength);
  assert.equal(h.outcomes.length, 1, "failure is reported exactly once");
});

test("a part that plays for more than 60 seconds is not a failure", async () => {
  const timers = makeFakeTimers();
  const h = buildPlayerHarness({ eventIds: ["e-long-part"], timers });
  const button = h.buttons[0];
  clickButton(h.doc, button);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(h.calls.length, 2, "the next part is requested while this one plays");

  timers.advance(120_000);
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(h.player.getReplyFailure("e-long-part"), null);
  assert.equal(failureNodeFor(button), null);
  assert.deepEqual(h.outcomes, []);
  assert.equal(
    h.controllers[1].signal.aborted,
    false,
    "the early request for the next part does not time out while this one plays",
  );
});

test("the 60-second timeout counts from when a part is needed, not from its early request", async () => {
  const timers = makeFakeTimers();
  const h = buildPlayerHarness({ eventIds: ["e-needed"], timers });
  const button = h.buttons[0];
  clickButton(h.doc, button);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();
  assert.equal(h.calls.length, 2, "part 2 is requested while part 1 plays");

  timers.advance(30_000);
  h.audio.emit("ended");
  timers.advance(59_000);
  assert.equal(h.player.getState(), PLAYER_STATES.LOADING);
  assert.equal(h.player.getReplyFailure("e-needed"), null);
  assert.equal(failureNodeFor(button), null);
  assert.equal(h.outcomes.length, 0);
  assert.equal(h.controllers[1].signal.aborted, false);

  timers.advance(1_000);
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.ok(failureNodeFor(button));
  assert.equal(h.controllers[1].signal.aborted, true);
  assert.deepEqual(h.player.getReplyFailure("e-needed"), {
    detail: "",
    offset: 10,
  });
  assert.deepEqual(h.outcomes, [
    { eventId: "e-needed", outcome: PLAYBACK_OUTCOMES.FAILED },
  ]);
});

test("Retry resumes at the first part not heard and requests only the remaining parts", async () => {
  const h = buildPlayerHarness({ eventIds: ["e-five"] });
  const button = h.buttons[0];

  clickButton(h.doc, button);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();
  h.audio.emit("ended");

  h.calls[1].resolve(speechResponse({ nextOffset: 20, done: false }));
  await flushMicrotasks();
  h.audio.emit("ended");

  assert.equal(h.calls.length, 3);
  assert.deepEqual(JSON.parse(h.calls[2].init.body), { offset: 20 });

  h.calls[2].reject(new Error("offline during part 3"));
  await flushMicrotasks();

  const node = failureNodeFor(button);
  assert.ok(node);
  assert.deepEqual(h.player.getReplyFailure("e-five"), {
    detail: "",
    offset: 20,
  });
  assert.equal(
    h.outcomes.filter((o) => o.outcome === PLAYBACK_OUTCOMES.FAILED).length,
    1,
  );

  clickButton(h.doc, node.querySelector("[data-reply-retry]"));
  assert.equal(h.calls.length, 4);
  assert.equal(h.calls[3].url, "/sessions/sess-1/replies/e-five/speech");
  assert.deepEqual(
    JSON.parse(h.calls[3].init.body),
    { offset: 20 },
    "Retry requests part 3 first",
  );

  h.calls[3].resolve(speechResponse({ nextOffset: 30, done: false }));
  await flushMicrotasks();

  assert.equal(
    h.player.getReplyFailure("e-five"),
    null,
    "a successful retry clears the failure",
  );
  assert.equal(failureNodeFor(button), null);
  assert.equal(h.calls.length, 5);
  assert.deepEqual(JSON.parse(h.calls[4].init.body), { offset: 30 });

  h.audio.emit("ended");
  h.calls[4].resolve(speechResponse({ nextOffset: 40, done: false }));
  await flushMicrotasks();
  assert.equal(h.calls.length, 6);
  assert.deepEqual(JSON.parse(h.calls[5].init.body), { offset: 40 });

  h.audio.emit("ended");
  h.calls[5].resolve(speechResponse({ nextOffset: 50, done: true }));
  await flushMicrotasks();
  h.audio.emit("ended");
  h.audio.emit("ended");

  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  assert.deepEqual(
    h.calls.map((call) => JSON.parse(call.init.body).offset),
    [0, 10, 20, 20, 30, 40],
    "parts 1 and 2 are not requested again and parts 4 and 5 follow part 3",
  );
  assert.deepEqual(h.outcomes, [
    { eventId: "e-five", outcome: PLAYBACK_OUTCOMES.FAILED },
    { eventId: "e-five", outcome: PLAYBACK_OUTCOMES.FINISHED },
  ]);
});

test("pressing play on a failed reply starts again from the beginning", async () => {
  const h = buildPlayerHarness({ eventIds: ["e-replay"] });
  const button = h.buttons[0];
  clickButton(h.doc, button);
  h.calls[0].resolve(speechResponse({ nextOffset: 10, done: false }));
  await flushMicrotasks();
  h.audio.emit("ended");
  h.calls[1].reject(new Error("offline"));
  await flushMicrotasks();
  assert.deepEqual(h.player.getReplyFailure("e-replay"), {
    detail: "",
    offset: 10,
  });
  assert.ok(failureNodeFor(button));

  clickButton(h.doc, button);
  assert.equal(h.calls.length, 3);
  assert.deepEqual(JSON.parse(h.calls[2].init.body), { offset: 0 });
});

test("Retry counts as starting a reply: it stops another reply and is disabled while recording", async () => {
  const h = buildPlayerHarness({ eventIds: ["e-fail", "e-other"] });
  const failedButton = h.buttons[0];
  const otherButton = h.buttons[1];

  clickButton(h.doc, failedButton);
  h.calls[0].reject(new Error("offline"));
  await flushMicrotasks();
  const node = failureNodeFor(failedButton);
  assert.ok(node);
  const retryButton = node.querySelector("[data-reply-retry]");

  clickButton(h.doc, otherButton);
  assert.equal(h.calls.length, 2);
  h.calls[1].resolve(speechResponse({ nextOffset: 10, done: true }));
  await flushMicrotasks();
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(h.player.getActiveEventId(), "e-other");

  clickButton(h.doc, retryButton);
  assert.deepEqual(h.outcomes, [
    { eventId: "e-fail", outcome: PLAYBACK_OUTCOMES.FAILED },
    { eventId: "e-other", outcome: PLAYBACK_OUTCOMES.STOPPED },
  ]);
  assert.equal(h.calls.length, 3);
  assert.equal(h.calls[2].url, "/sessions/sess-1/replies/e-fail/speech");
  assert.deepEqual(JSON.parse(h.calls[2].init.body), { offset: 0 });
  assert.equal(h.player.getActiveEventId(), "e-fail");
  assert.ok(h.audio.pauseCalls >= 1, "the other reply was silenced before retrying");

  h.doc.emitEvent(RECORDING_START_EVENT);
  assert.equal(retryButton.disabled, true, "Retry is disabled while recording");
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);

  const callsBefore = h.calls.length;
  clickButton(h.doc, retryButton);
  assert.equal(h.calls.length, callsBefore, "a disabled Retry starts nothing");

  h.doc.emitEvent(RECORDING_END_EVENT);
  assert.equal(retryButton.disabled, false);

  clickButton(h.doc, retryButton);
  assert.equal(h.calls.length, callsBefore + 1);
  assert.equal(h.calls[callsBefore].url, "/sessions/sess-1/replies/e-fail/speech");
  h.calls[callsBefore].resolve(speechResponse({ nextOffset: 10, done: true }));
  await flushMicrotasks();
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  assert.equal(h.player.getReplyFailure("e-fail"), null);
  assert.equal(failureNodeFor(failedButton), null);
});

test("the message and Retry survive a transcript update and the reply text is unchanged", async () => {
  const h = buildPlayerHarness({ eventIds: ["e-swap"] });
  const oldButton = h.buttons[0];
  h.doc.replyText = new FakeElement(h.doc, "div");
  h.doc.replyText.textContent = "The reply text stays readable.";
  const composer = new FakeElement(h.doc, "div");
  composer.textContent = "composer";

  clickButton(h.doc, oldButton);
  h.calls[0].resolve(
    speechResponse({
      ok: false,
      status: 503,
      errorDetail: "No provider meets the restriction.",
    }),
  );
  await flushMicrotasks();
  assert.ok(failureNodeFor(oldButton));

  const newButton = makeReplyButton(h.doc, "e-swap");
  h.doc.buttons = [newButton];
  h.doc.dispatch("htmx:afterSwap", {});
  h.doc.dispatch("htmx:after:swap", {});

  const node = failureNodeFor(newButton);
  assert.ok(node, "Retry is put back next to the re-rendered reply");
  assert.equal(
    node.querySelector("[data-reply-failure-message]").textContent,
    "Could not be read aloud",
  );
  const detail = node.querySelector("[data-reply-failure-detail]");
  assert.equal(detail.textContent, "No provider meets the restriction.");
  assert.equal(detail.hidden, false);
  assert.ok(node.querySelector("[data-reply-retry]"));
  assert.equal(h.player.getMessage(), "Could not be read aloud.");
  assert.equal(h.doc.statusEl.textContent, "Could not be read aloud.");
  assert.equal(failureNodeFor(oldButton), null, "the old failure node moved with the reply");
  assert.equal(h.doc.replyText.textContent, "The reply text stays readable.");
  assert.equal(composer.textContent, "composer");
  assert.equal(
    h.outcomes.filter((o) => o.outcome === PLAYBACK_OUTCOMES.FAILED).length,
    1,
    "failure is reported once",
  );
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
