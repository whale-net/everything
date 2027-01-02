import assert from "node:assert/strict";

import {
  AUDIO_UNLOCK_DATA_URL,
  PLAYBACK_OUTCOMES,
  PLAYER_STATES,
  RECORDING_END_EVENT,
  RECORDING_START_EVENT,
  REPLY_PLAY_SELECTOR,
  createPlayer,
} from "./player.js";
import {
  BLOCKED_PLAY_SELECTOR,
  BLOCKED_SOUND_SELECTOR,
  READ_ALOUD_PREF,
  READ_ALOUD_TOGGLE_SELECTOR,
  createReadAloud,
} from "./read_aloud.js";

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

function notAllowedError() {
  const error = new Error("play() failed because the user did not interact with the document");
  error.name = "NotAllowedError";
  return error;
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
  };
}

async function settle() {
  for (let i = 0; i < 4; i++) await Promise.resolve();
  await new Promise((resolve) => setImmediate(resolve));
  for (let i = 0; i < 4; i++) await Promise.resolve();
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
    this.checked = false;
    this.listeners = new Map();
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
    if (name === "hidden") this.hidden = false;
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

  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set());
    this.listeners.get(type).add(fn);
  }

  removeEventListener(type, fn) {
    const set = this.listeners.get(type);
    if (set) set.delete(fn);
  }

  dispatchEvent(type, event = {}) {
    const payload = { type, ...event };
    const set = this.listeners.get(type);
    if (set) {
      for (const fn of [...set]) fn(payload);
    }
    return payload;
  }

  focus() {}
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

function makeBlockedRegion(doc) {
  const root = new FakeElement(doc, "div", { "data-reply-blocked": "", hidden: "" });
  const notice = new FakeElement(doc, "span", { role: "alert" });
  notice.textContent = "Your browser blocked sound";
  const button = new FakeElement(doc, "button", {
    type: "button",
    "data-reply-blocked-play": "",
  });
  button.textContent = "Play waiting replies";
  root.appendChild(notice);
  root.appendChild(button);
  return root;
}

function failureNodesIn(doc) {
  const found = [];
  for (const button of doc.replies) {
    const parent = button.parentNode;
    if (!parent) continue;
    for (const child of parent.children) {
      if (child.hasAttribute("data-reply-failure")) found.push(child);
    }
  }
  return found;
}

function makeReplyButton(doc, eventId) {
  const row = new FakeElement(doc, "div");
  const button = new FakeElement(doc, "button", {
    type: "button",
    "data-reply-play": "",
    "data-reply-event-id": eventId,
    "aria-label": "Read this reply aloud",
    title: "Read this reply aloud",
  });
  const labelEl = new FakeElement(doc, "span", { "data-reply-label": "" });
  labelEl.textContent = "Read aloud";
  button.appendChild(labelEl);
  row.appendChild(button);
  button.eventId = eventId;
  return button;
}

function makeFakeDocument() {
  const listeners = new Map();
  const doc = {
    activeElement: null,
    replies: [],
    toolRows: [],
    statusEl: null,
    toggleEl: null,
    failureTemplate: null,
    blockedEl: null,
    querySelector(selector) {
      if (selector === "[data-reply-player-message]") return this.statusEl;
      if (selector === "[data-reply-failure-template]") return this.failureTemplate;
      if (selector === READ_ALOUD_TOGGLE_SELECTOR) return this.toggleEl;
      if (selector === BLOCKED_SOUND_SELECTOR) return this.blockedEl;
      return null;
    },
    querySelectorAll(selector) {
      if (selector === REPLY_PLAY_SELECTOR) return this.replies;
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
    setTranscript({ replies = [], tools = [] } = {}) {
      this.replies = replies.map((eventId) => makeReplyButton(doc, eventId));
      this.toolRows = tools.map(
        (eventId) => new FakeElement(doc, "div", { "data-event-id": eventId }),
      );
    },
  };
  doc.statusEl = new FakeElement(doc, "span", { "data-reply-player-message": "" });
  doc.toggleEl = new FakeElement(doc, "input", {
    type: "checkbox",
    "data-reply-read-aloud": "",
  });
  doc.failureTemplate = makeReplyFailureTemplate(doc);
  doc.blockedEl = makeBlockedRegion(doc);
  return doc;
}

function makeFakeAudio(options = {}) {
  const listeners = new Map();
  return {
    _src: "",
    srcHistory: [],
    plays: [],
    pauseCalls: 0,
    playCalls: 0,
    requireTap: Boolean(options.requireTap),
    granted: !options.requireTap,
    tapActive: false,
    playOverride: null,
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
    load() {},
    play() {
      this.playCalls += 1;
      this.plays.push({ src: this._src, inTap: this.tapActive, granted: this.granted });
      const override = typeof this.playOverride === "function" ? this.playOverride(this) : null;
      if (override) return Promise.reject(override);
      if (this.requireTap && !this.granted && !this.tapActive) {
        return Promise.reject(notAllowedError());
      }
      this.granted = true;
      return Promise.resolve();
    },
    emit(type) {
      const set = listeners.get(type);
      if (set) {
        for (const fn of [...set]) fn({ type });
      }
    },
  };
}

function speechResponse({ nextOffset, done } = {}) {
  const contentType = "audio/mpeg";
  return {
    ok: true,
    status: 200,
    url: "",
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
      return { fakeBlob: "audio-bytes", type: contentType };
    },
  };
}

function makeFakeLocalStorage() {
  const data = new Map();
  return {
    getItem(key) {
      return data.has(key) ? data.get(key) : null;
    },
    setItem(key, value) {
      data.set(key, String(value));
    },
    removeItem(key) {
      data.delete(key);
    },
    clear() {
      data.clear();
    },
  };
}

function buildReadAloudHarness(options = {}) {
  const doc = makeFakeDocument();
  if (options.toggle) doc.toggleEl = options.toggle;
  doc.setTranscript({
    replies: options.initialReplies || [],
    tools: options.initialTools || [],
  });
  const audio = options.audio || makeFakeAudio({ requireTap: options.requireTap });
  const timers = options.timers || null;
  const prefMemory = new Map(Object.entries(options.prefs || {}));
  const getPref =
    typeof options.getPref === "function"
      ? options.getPref
      : (name) => prefMemory.get(name) === true;
  const setPref =
    typeof options.setPref === "function"
      ? options.setPref
      : (name, value) => {
          prefMemory.set(name, Boolean(value));
        };

  const calls = [];
  let urlSeq = 0;
  function fetchFn(url, init) {
    const pending = deferred();
    const match = /\/replies\/([^/]+)\/speech$/.exec(String(url));
    let offset = 0;
    try {
      offset = JSON.parse(init.body).offset;
    } catch {
      offset = 0;
    }
    const call = {
      url,
      eventId: match ? decodeURIComponent(match[1]) : "",
      offset,
      pending,
      resolved: false,
      rejected: false,
      resolve(response) {
        this.resolved = true;
        pending.resolve(response);
      },
      reject(error) {
        this.rejected = true;
        pending.reject(error);
      },
    };
    calls.push(call);
    return pending.promise;
  }

  class FakeAbortController {
    constructor() {
      this.signal = { aborted: false };
    }

    abort() {
      this.signal.aborted = true;
    }
  }

  const outcomes = [];
  const playerDeps = {
    audio,
    sessionId: options.sessionId || "sess-1",
    document: doc,
    fetch: fetchFn,
    clock: timers ? () => timers.now : () => 1_000_000,
    AbortController: FakeAbortController,
    audioStore: null,
    userKey: "",
    createObjectURL() {
      urlSeq += 1;
      return `blob:read-aloud-${urlSeq}`;
    },
    revokeObjectURL() {},
  };
  if (timers) {
    playerDeps.setTimeout = timers.setTimeout;
    playerDeps.clearTimeout = timers.clearTimeout;
  }
  const player = createPlayer(playerDeps);
  player.onOutcome((event) => outcomes.push(event));

  const readAloud = createReadAloud({
    player,
    document: doc,
    getPref,
    setPref,
  });

  return {
    doc,
    audio,
    player,
    readAloud,
    outcomes,
    calls,
    prefMemory,
    updateTranscript({ replies, tools = [] }) {
      doc.setTranscript({ replies, tools });
      doc.dispatch("htmx:afterSwap", {});
    },
    reRenderWithBothSwapEvents({ replies, tools = [] }) {
      doc.setTranscript({ replies, tools });
      doc.dispatch("htmx:after:swap", {});
      doc.dispatch("htmx:afterSwap", {});
    },
    setToggle(value) {
      doc.toggleEl.checked = Boolean(value);
      doc.toggleEl.dispatchEvent("change");
    },
    // tap runs fn as a user gesture: the browser lets a play call inside it
    // succeed on an element that refuses sound outside a gesture.
    tap(fn) {
      audio.tapActive = true;
      try {
        fn();
      } finally {
        audio.tapActive = false;
      }
    },
    tapToggle(value) {
      this.tap(() => this.setToggle(value));
    },
    tapPlay(eventId) {
      this.tap(() => this.clickPlay(eventId));
    },
    blockedShown() {
      return !doc.blockedEl.hidden && !doc.blockedEl.hasAttribute("hidden");
    },
    blockedButtons() {
      return doc.blockedEl.querySelectorAll(BLOCKED_PLAY_SELECTOR);
    },
    tapBlockedButton() {
      const button = this.blockedButtons()[0];
      assert.ok(button, "the blocked-sound button is on the page");
      this.tap(() => {
        doc.dispatch("click", { target: button, preventDefault() {} });
      });
    },
    button(eventId) {
      return (
        doc.replies.find(
          (button) => button.getAttribute("data-reply-event-id") === eventId,
        ) || null
      );
    },
    clickPlay(eventId) {
      const button = this.button(eventId);
      assert.ok(button, `reply control for ${eventId} is not on the page`);
      doc.dispatch("click", { target: button, preventDefault() {} });
    },
    requested() {
      return calls.map((call) => call.eventId);
    },
    dispose() {
      readAloud.dispose();
      player.dispose();
    },
  };
}

async function finishActiveReply(harness) {
  const call = harness.calls[harness.calls.length - 1];
  assert.ok(
    call && !call.resolved && !call.rejected,
    "expected a pending speech request",
  );
  call.resolve(
    speechResponse({ nextOffset: (call.offset || 0) + 10, done: true }),
  );
  await settle();
  assert.equal(
    harness.player.getState(),
    PLAYER_STATES.PLAYING,
    "the reply's speech started",
  );
  harness.audio.emit("ended");
  await settle();
}

async function failActiveReply(harness, error = new Error("network down")) {
  const call = harness.calls[harness.calls.length - 1];
  assert.ok(
    call && !call.resolved && !call.rejected,
    "expected a pending speech request",
  );
  call.reject(error);
  await settle();
}

test("first visit is off and reads nothing until turned on, and the choice survives a reload on another session's page", async () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  try {
    const store = makeFakeLocalStorage();
    globalThis.localStorage = store;
    let pageSeq = 0;
    const loadPrefs = () =>
      import(`./voice_prefs.js?read-aloud-page=${++pageSeq}`);

    const firstPrefs = await loadPrefs();
    const first = buildReadAloudHarness({
      sessionId: "sess-1",
      initialReplies: ["e-old-1"],
      getPref: firstPrefs.getPref,
      setPref: firstPrefs.setPref,
    });
    assert.equal(first.readAloud.isEnabled(), false, "off on first visit");
    assert.equal(first.doc.toggleEl.checked, false, "toggle starts unchecked");

    first.updateTranscript({ replies: ["e-old-1", "e-new-1"] });
    await settle();
    assert.deepEqual(
      first.requested(),
      [],
      "a new reply requests nothing while off",
    );

    first.setToggle(true);
    assert.equal(first.readAloud.isEnabled(), true);
    assert.equal(
      store.getItem(READ_ALOUD_PREF),
      "true",
      "choice stored under the read-aloud pref name",
    );

    first.updateTranscript({ replies: ["e-old-1", "e-new-1", "e-new-2"] });
    await settle();
    assert.deepEqual(
      first.requested(),
      ["e-new-2"],
      "turning it on does not bring back e-new-1",
    );
    await finishActiveReply(first);
    first.dispose();

    const reloadedPrefs = await loadPrefs();
    assert.equal(
      reloadedPrefs.getPref(READ_ALOUD_PREF),
      true,
      "the pref survives a reload",
    );
    const second = buildReadAloudHarness({
      sessionId: "sess-2",
      initialReplies: ["e-old-2"],
      getPref: reloadedPrefs.getPref,
      setPref: reloadedPrefs.setPref,
    });
    assert.equal(
      second.readAloud.isEnabled(),
      true,
      "remembered on another session's page",
    );
    assert.equal(
      second.doc.toggleEl.checked,
      true,
      "toggle reflects the remembered choice",
    );
    assert.deepEqual(
      second.requested(),
      [],
      "old replies on the reloaded page are not read",
    );
    second.updateTranscript({ replies: ["e-old-2", "e-new-3"] });
    await settle();
    assert.deepEqual(second.requested(), ["e-new-3"]);
    await finishActiveReply(second);
    second.dispose();
  } finally {
    if (previous) {
      Object.defineProperty(globalThis, "localStorage", previous);
    } else {
      delete globalThis.localStorage;
    }
  }
});

test("three replies in one turn are heard in order, each once, with the first starting before the turn ends", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  assert.equal(h.readAloud.isEnabled(), true);

  h.updateTranscript({ replies: ["e1"] });
  await settle();
  assert.deepEqual(
    h.requested(),
    ["e1"],
    "the first reply starts before the turn ends",
  );

  h.updateTranscript({ replies: ["e1"], tools: ["t1"] });
  h.updateTranscript({ replies: ["e1", "e2"], tools: ["t1"] });
  await settle();
  assert.deepEqual(
    h.requested(),
    ["e1"],
    "only the playing reply requests speech",
  );
  assert.deepEqual(h.readAloud.getQueue(), ["e2"]);

  h.updateTranscript({ replies: ["e1", "e2"], tools: ["t1", "t2"] });
  h.updateTranscript({ replies: ["e1", "e2", "e3"], tools: ["t1", "t2"] });
  await settle();
  assert.deepEqual(h.requested(), ["e1"]);
  assert.deepEqual(h.readAloud.getQueue(), ["e2", "e3"]);

  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e1", "e2"]);

  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e1", "e2", "e3"]);

  await finishActiveReply(h);
  assert.deepEqual(
    h.requested(),
    ["e1", "e2", "e3"],
    "each reply is read once, in order",
  );
  assert.deepEqual(h.readAloud.getQueue(), []);
  assert.ok(
    h.readAloud.getQueue().length === 0 && h.doc.toolRows.length === 2,
    "tool-only rows carry no reply control and are never read",
  );
  h.dispose();
});

test("stopping the second reply starts the third and never replays the stopped one", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  h.updateTranscript({ replies: ["e1", "e2", "e3"] });
  await settle();
  assert.deepEqual(h.requested(), ["e1"]);

  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e1", "e2"]);
  assert.equal(h.player.getActiveEventId(), "e2");

  h.clickPlay("e2");
  await settle();
  assert.equal(
    h.player.getActiveEventId(),
    "e3",
    "stopping the second starts the third",
  );
  assert.deepEqual(h.requested(), ["e1", "e2", "e3"]);
  assert.ok(
    h.outcomes.some(
      (o) => o.eventId === "e2" && o.outcome === PLAYBACK_OUTCOMES.STOPPED,
    ),
    "stopping emits a stopped outcome",
  );

  await finishActiveReply(h);
  assert.deepEqual(
    h.requested(),
    ["e1", "e2", "e3"],
    "the stopped reply is never requested again",
  );
  assert.deepEqual(h.readAloud.getQueue(), []);
  h.dispose();
});

test("a failing second reply shows its Retry and the third still starts", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  h.updateTranscript({ replies: ["e1", "e2", "e3"] });
  await settle();
  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e1", "e2"]);

  await failActiveReply(h);
  assert.deepEqual(
    h.requested(),
    ["e1", "e2", "e3"],
    "the third starts after the second fails",
  );
  assert.ok(
    h.outcomes.some(
      (o) => o.eventId === "e2" && o.outcome === PLAYBACK_OUTCOMES.FAILED,
    ),
    "the failing reply emits a failed outcome",
  );
  assert.ok(h.player.getReplyFailure("e2"), "the failed reply keeps its failure");

  const button = h.button("e2");
  const failure = button.parentNode.children.find((child) =>
    child.hasAttribute("data-reply-failure"),
  );
  assert.ok(failure, "the failed reply shows the failure notice");
  const retry = failure.querySelector("[data-reply-retry]");
  assert.ok(retry, "the failed reply offers Retry");
  assert.equal(retry.textContent, "Retry");

  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e1", "e2", "e3"]);
  h.dispose();
});

test("replies already on the page are never read on load or when the toggle is turned on", async () => {
  const off = buildReadAloudHarness({
    initialReplies: ["e-old-1", "e-old-2"],
  });
  assert.equal(off.readAloud.isEnabled(), false);
  assert.deepEqual(off.requested(), []);

  off.setToggle(true);
  await settle();
  assert.deepEqual(
    off.requested(),
    [],
    "turning the toggle on does not read old replies",
  );

  off.updateTranscript({ replies: ["e-old-1", "e-old-2", "e-new"] });
  await settle();
  assert.deepEqual(
    off.requested(),
    ["e-new"],
    "only the reply that arrives after the toggle is read",
  );
  await finishActiveReply(off);
  off.dispose();

  const on = buildReadAloudHarness({
    prefs: { "read-aloud": true },
    initialReplies: ["e-old-1"],
  });
  assert.equal(on.readAloud.isEnabled(), true);
  assert.deepEqual(
    on.requested(),
    [],
    "old replies are not read on page load with the toggle on",
  );
  on.updateTranscript({ replies: ["e-old-1", "e-new"] });
  await settle();
  assert.deepEqual(on.requested(), ["e-new"]);
  await finishActiveReply(on);
  on.dispose();
});

test("re-rendering and reconnecting never queue a reply twice, and replies posted while offline are read once in order", async () => {
  const h = buildReadAloudHarness({
    prefs: { "read-aloud": true },
    initialReplies: ["e-old"],
  });
  assert.deepEqual(h.requested(), []);

  h.updateTranscript({ replies: ["e-old", "e-read"] });
  await settle();
  assert.deepEqual(h.requested(), ["e-read"]);
  await finishActiveReply(h);

  h.updateTranscript({ replies: ["e-old", "e-read", "e-stop"] });
  await settle();
  assert.deepEqual(h.requested(), ["e-read", "e-stop"]);
  h.clickPlay("e-stop");
  await settle();
  assert.ok(
    h.outcomes.some(
      (o) => o.eventId === "e-stop" && o.outcome === PLAYBACK_OUTCOMES.STOPPED,
    ),
  );
  assert.deepEqual(h.requested(), ["e-read", "e-stop"]);

  // While disconnected, two replies are posted. On reconnect the server
  // re-reads the whole transcript in one swap.
  const all = ["e-old", "e-read", "e-stop", "e-off1", "e-off2"];
  h.updateTranscript({ replies: all });
  await settle();
  assert.deepEqual(
    h.requested(),
    ["e-read", "e-stop", "e-off1"],
    "replies missed while disconnected are read once, in order",
  );
  assert.deepEqual(h.readAloud.getQueue(), ["e-off2"]);

  const callsBeforeReRender = h.calls.length;
  for (let i = 0; i < 10; i++) {
    if (i % 2 === 0) h.reRenderWithBothSwapEvents({ replies: all });
    else h.updateTranscript({ replies: all });
    await settle();
  }
  assert.equal(
    h.calls.length,
    callsBeforeReRender,
    "ten re-renders of the same transcript request nothing new",
  );
  assert.deepEqual(
    h.readAloud.getQueue(),
    ["e-off2"],
    "a waiting reply is not queued twice",
  );

  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e-read", "e-stop", "e-off1", "e-off2"]);

  // The finished replies vanish and return in a later swap; they stay seen.
  h.updateTranscript({ replies: ["e-old", "e-off1", "e-off2"] });
  await settle();
  assert.deepEqual(h.requested(), ["e-read", "e-stop", "e-off1", "e-off2"]);
  h.updateTranscript({ replies: all });
  await settle();
  assert.deepEqual(
    h.requested(),
    ["e-read", "e-stop", "e-off1", "e-off2"],
    "a reply that vanishes and returns is never requested twice",
  );
  h.dispose();
});

test("turning the toggle off mid-queue stops playback, empties the queue, and turning it on again resumes nothing", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  h.updateTranscript({ replies: ["e1", "e2", "e3"] });
  await settle();
  assert.deepEqual(h.requested(), ["e1"]);
  assert.deepEqual(h.readAloud.getQueue(), ["e2", "e3"]);

  h.setToggle(false);
  await settle();
  assert.equal(h.readAloud.isEnabled(), false);
  assert.equal(h.prefMemory.get(READ_ALOUD_PREF), false);
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE, "playback stopped");
  assert.ok(
    h.outcomes.some(
      (o) => o.eventId === "e1" && o.outcome === PLAYBACK_OUTCOMES.STOPPED,
    ),
  );
  assert.deepEqual(h.readAloud.getQueue(), []);
  assert.deepEqual(h.requested(), ["e1"], "no further speech is requested");

  h.audio.emit("ended");
  await settle();
  assert.deepEqual(h.requested(), ["e1"]);

  h.setToggle(true);
  await settle();
  assert.deepEqual(
    h.requested(),
    ["e1"],
    "turning it on again brings nothing back",
  );

  h.updateTranscript({ replies: ["e1", "e2", "e3", "e4"] });
  await settle();
  assert.deepEqual(
    h.requested(),
    ["e1", "e4"],
    "a reply arriving after it is turned on is read",
  );
  await finishActiveReply(h);
  h.dispose();
});

test("a recording silences playback and holds waiting replies until it ends or is cancelled", async () => {
  const ended = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  ended.updateTranscript({ replies: ["e1", "e2", "e3"] });
  await settle();
  assert.deepEqual(ended.requested(), ["e1"]);
  assert.deepEqual(ended.readAloud.getQueue(), ["e2", "e3"]);

  ended.doc.dispatch(RECORDING_START_EVENT, {});
  await settle();
  assert.equal(ended.player.getState(), PLAYER_STATES.IDLE);
  assert.ok(
    ended.outcomes.some(
      (o) => o.eventId === "e1" && o.outcome === PLAYBACK_OUTCOMES.STOPPED,
    ),
    "the reply the recording interrupted counts as stopped",
  );
  assert.deepEqual(
    ended.requested(),
    ["e1"],
    "nothing starts during the recording",
  );
  assert.deepEqual(
    ended.readAloud.getQueue(),
    ["e2", "e3"],
    "waiting replies stay queued during the recording",
  );

  ended.updateTranscript({ replies: ["e1", "e2", "e3", "e4"] });
  await settle();
  assert.deepEqual(ended.requested(), ["e1"]);
  assert.deepEqual(ended.readAloud.getQueue(), ["e2", "e3", "e4"]);

  ended.doc.dispatch(RECORDING_END_EVENT, {});
  await settle();
  assert.deepEqual(
    ended.requested(),
    ["e1", "e2"],
    "reading resumes after the recording ends",
  );
  await finishActiveReply(ended);
  await finishActiveReply(ended);
  await finishActiveReply(ended);
  assert.deepEqual(
    ended.requested(),
    ["e1", "e2", "e3", "e4"],
    "the interrupted reply is not replayed after the recording",
  );
  ended.dispose();

  // Cancelling a recording ends it on the same event; both waiting replies
  // are read afterwards.
  const cancelled = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  cancelled.updateTranscript({ replies: ["e1", "e2", "e3"] });
  await settle();
  assert.deepEqual(cancelled.requested(), ["e1"]);
  cancelled.doc.dispatch(RECORDING_START_EVENT, {});
  await settle();
  assert.deepEqual(cancelled.requested(), ["e1"]);
  assert.deepEqual(cancelled.readAloud.getQueue(), ["e2", "e3"]);

  cancelled.doc.dispatch(RECORDING_END_EVENT, {});
  await settle();
  assert.deepEqual(
    cancelled.requested(),
    ["e1", "e2"],
    "reading resumes after a cancelled recording",
  );
  await finishActiveReply(cancelled);
  assert.deepEqual(cancelled.requested(), ["e1", "e2", "e3"]);
  await finishActiveReply(cancelled);
  cancelled.dispose();
});

test("pressing play on a waiting reply plays it now; pressing play on another interrupts and the queue goes on", async () => {
  const waiting = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  waiting.updateTranscript({ replies: ["e1", "e2", "e3"] });
  await settle();
  assert.deepEqual(waiting.requested(), ["e1"]);
  assert.deepEqual(waiting.readAloud.getQueue(), ["e2", "e3"]);

  waiting.clickPlay("e3");
  await settle();
  assert.deepEqual(
    waiting.requested(),
    ["e1", "e3"],
    "the pressed waiting reply plays immediately",
  );
  assert.ok(
    waiting.outcomes.some(
      (o) => o.eventId === "e1" && o.outcome === PLAYBACK_OUTCOMES.STOPPED,
    ),
  );
  assert.deepEqual(
    waiting.readAloud.getQueue(),
    ["e2"],
    "the pressed reply leaves the queue",
  );
  await finishActiveReply(waiting);
  assert.deepEqual(waiting.requested(), ["e1", "e3", "e2"]);
  await finishActiveReply(waiting);
  assert.deepEqual(waiting.readAloud.getQueue(), []);
  waiting.dispose();

  const other = buildReadAloudHarness({
    prefs: { "read-aloud": true },
    initialReplies: ["e-old"],
  });
  other.updateTranscript({ replies: ["e-old", "e1"] });
  await settle();
  other.updateTranscript({ replies: ["e-old", "e1", "e2"] });
  await settle();
  assert.deepEqual(other.requested(), ["e1"]);
  assert.deepEqual(other.readAloud.getQueue(), ["e2"]);

  other.clickPlay("e-old");
  await settle();
  assert.deepEqual(
    other.requested(),
    ["e1", "e-old"],
    "pressing another reply interrupts the current one",
  );
  assert.ok(
    other.outcomes.some(
      (o) => o.eventId === "e1" && o.outcome === PLAYBACK_OUTCOMES.STOPPED,
    ),
  );
  assert.deepEqual(
    other.readAloud.getQueue(),
    ["e2"],
    "the queue continues after the interrupting reply",
  );
  await finishActiveReply(other);
  assert.deepEqual(other.requested(), ["e1", "e-old", "e2"]);
  await finishActiveReply(other);
  other.dispose();
});

test("a page reloaded with the toggle on shows the blocked message and one button, and requests no speech, when the browser refuses sound", async () => {
  const h = buildReadAloudHarness({
    prefs: { "read-aloud": true },
    requireTap: true,
    initialReplies: ["e-old"],
  });
  assert.equal(h.readAloud.isEnabled(), true);
  assert.equal(h.blockedShown(), false, "nothing is blocked before a reply is due");

  h.updateTranscript({ replies: ["e-old", "e1"] });
  await settle();

  assert.deepEqual(
    h.requested(),
    [],
    "no speech is requested while nobody can hear it",
  );
  assert.equal(h.blockedShown(), true, "the status region says sound is blocked");
  assert.match(h.doc.blockedEl.textContent, /Your browser blocked sound/);
  const buttons = h.blockedButtons();
  assert.equal(buttons.length, 1, "exactly one button is offered");
  assert.match(buttons[0].textContent, /Play waiting replies/);
  assert.equal(h.player.getMessage(), "", "blocked sound is not a failure message");
  assert.equal(h.player.getReplyFailure("e1"), null, "blocked sound records no failure");
  assert.deepEqual(h.readAloud.getQueue(), ["e1"], "the reply waits for the tap");
  h.dispose();
});

test("waiting replies gather behind one blocked button; one tap plays all three in order and a fourth needs no tap", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true }, requireTap: true });
  h.updateTranscript({ replies: ["e1"] });
  await settle();
  assert.equal(h.blockedShown(), true);

  h.updateTranscript({ replies: ["e1", "e2"] });
  h.updateTranscript({ replies: ["e1", "e2", "e3"] });
  await settle();
  assert.deepEqual(h.requested(), [], "no speech is requested while blocked");
  assert.equal(h.blockedShown(), true);
  assert.equal(
    h.blockedButtons().length,
    1,
    "still one button however many replies wait",
  );
  assert.deepEqual(h.readAloud.getQueue(), ["e1", "e2", "e3"]);

  h.tapBlockedButton();
  await settle();
  assert.equal(h.blockedShown(), false, "the message goes away after the tap");
  assert.deepEqual(h.requested(), ["e1"], "the first waiting reply starts");

  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e1", "e2"]);
  await finishActiveReply(h);
  assert.deepEqual(h.requested(), ["e1", "e2", "e3"], "all three play in order");
  await finishActiveReply(h);

  h.updateTranscript({ replies: ["e1", "e2", "e3", "e4"] });
  await settle();
  assert.deepEqual(
    h.requested(),
    ["e1", "e2", "e3", "e4"],
    "a later reply plays with no tap",
  );
  assert.equal(h.blockedShown(), false, "the message never returns");
  await finishActiveReply(h);
  h.dispose();
});

test("the tap calls play on the page's audio element with the embedded silent clip before any awaited work", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true }, requireTap: true });
  h.updateTranscript({ replies: ["e1"] });
  await settle();
  assert.equal(h.blockedShown(), true);

  const playsBefore = h.audio.plays.length;
  h.tapBlockedButton();
  const plays = h.audio.plays.slice(playsBefore);
  assert.equal(plays.length, 1, "exactly one play call came from the tap");
  assert.equal(plays[0].inTap, true, "play was called inside the tap's event handler");
  assert.equal(plays[0].src, AUDIO_UNLOCK_DATA_URL, "the tap plays the embedded silent clip");
  assert.equal(h.calls.length, 0, "no speech request started before the tap returned");
  assert.equal(h.audio.src, AUDIO_UNLOCK_DATA_URL);

  await settle();
  assert.deepEqual(h.requested(), ["e1"]);
  h.dispose();
});

test("turning the toggle on by hand unlocks the element so the message never appears", async () => {
  const h = buildReadAloudHarness({ requireTap: true, initialReplies: ["e-old"] });
  assert.equal(h.readAloud.isEnabled(), false);

  h.tapToggle(true);
  await settle();
  assert.equal(h.readAloud.isEnabled(), true);
  assert.equal(h.audio.granted, true, "the hand toggle unlocked the audio element");
  assert.equal(h.blockedShown(), false, "the hand toggle never shows the message");
  assert.ok(
    h.audio.plays.some((p) => p.inTap && p.src === AUDIO_UNLOCK_DATA_URL),
    "the hand toggle played the silent clip inside the change handler",
  );

  h.updateTranscript({ replies: ["e-old", "e1"] });
  await settle();
  assert.deepEqual(h.requested(), ["e1"], "the reply plays with no tap");
  assert.equal(h.blockedShown(), false);
  await finishActiveReply(h);
  h.dispose();
});

test("pressing a play control while the message shows unlocks, clears the message, and the waiting replies follow the pressed one", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true }, requireTap: true });
  h.updateTranscript({ replies: ["e1", "e2"] });
  await settle();
  assert.equal(h.blockedShown(), true);
  assert.deepEqual(h.requested(), []);

  h.tapPlay("e2");
  await settle();
  assert.equal(h.blockedShown(), false, "pressing a play control clears the message");
  assert.equal(h.audio.granted, true, "the play control unlocked the element");
  assert.deepEqual(h.requested(), ["e2"], "the pressed reply plays first");
  assert.deepEqual(h.readAloud.getQueue(), ["e1"], "the other waiting reply stays queued");

  await finishActiveReply(h);
  assert.deepEqual(
    h.requested(),
    ["e2", "e1"],
    "the waiting reply follows the pressed one",
  );
  await finishActiveReply(h);
  h.dispose();
});

test("waiting for the tap never becomes a failure after more than 60 seconds, and turning the toggle off clears the message and queue", async () => {
  const timers = makeFakeTimers();
  const h = buildReadAloudHarness({
    prefs: { "read-aloud": true },
    requireTap: true,
    timers,
  });
  h.updateTranscript({ replies: ["e1", "e2"] });
  await settle();
  assert.equal(h.blockedShown(), true);

  timers.advance(61_000);
  await settle();
  assert.deepEqual(h.requested(), [], "still nothing is requested while blocked");
  assert.equal(h.player.getMessage(), "", "no failure message appears");
  assert.equal(h.player.getReplyFailure("e1"), null, "no failure is recorded");
  assert.equal(failureNodesIn(h.doc).length, 0, "no Retry control appears");
  assert.equal(h.blockedShown(), true, "the message stays after 60 seconds of waiting");

  h.setToggle(false);
  await settle();
  assert.equal(h.blockedShown(), false, "turning the toggle off removes the message");
  assert.deepEqual(h.readAloud.getQueue(), [], "turning the toggle off empties the queue");
  assert.deepEqual(h.requested(), [], "nothing was requested");
  h.dispose();
});

test("the blocked message survives transcript updates and a non-gesture error still takes the failure path", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true }, requireTap: true });
  h.updateTranscript({ replies: ["e1"] });
  await settle();
  assert.equal(h.blockedShown(), true);

  for (let i = 0; i < 5; i++) {
    h.reRenderWithBothSwapEvents({ replies: ["e1"] });
    await settle();
    assert.equal(h.blockedShown(), true, "the message survives a transcript update");
    assert.equal(h.blockedButtons().length, 1, "still one button after updates");
  }
  assert.deepEqual(h.requested(), [], "no speech is requested across updates");
  h.dispose();

  const generic = buildReadAloudHarness({ prefs: { "read-aloud": true } });
  generic.audio.playOverride = (audio) =>
    audio.src === AUDIO_UNLOCK_DATA_URL ? null : new Error("decode failed");
  generic.updateTranscript({ replies: ["e1"] });
  await settle();
  assert.equal(generic.blockedShown(), false, "a generic playback error never shows the blocked message");
  assert.equal(generic.calls.length, 1, "the speech request was made");
  generic.calls[0].resolve(speechResponse({ nextOffset: 10, done: true }));
  await settle();
  assert.equal(generic.player.getMessage(), "Could not be read aloud.", "a generic playback error is a failure");
  assert.ok(generic.player.getReplyFailure("e1"), "the failure keeps its Retry");
  assert.equal(failureNodesIn(generic.doc).length, 1, "the Retry control appears");
  assert.equal(generic.blockedShown(), false, "blocked sound is not shown for a generic error");
  generic.dispose();
});

test("if the browser refuses sound again later, the blocked message and one button return and a second tap plays the reply", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true }, requireTap: true });
  h.updateTranscript({ replies: ["e1"] });
  await settle();
  h.tapBlockedButton();
  await settle();
  assert.deepEqual(h.requested(), ["e1"]);
  await finishActiveReply(h);
  assert.equal(h.blockedShown(), false);

  // The element's sound permission is lost and the next reply is refused.
  h.audio.granted = false;
  h.updateTranscript({ replies: ["e1", "e2"] });
  await settle();
  assert.equal(h.calls.length, 2, "the second reply's speech was requested");
  h.calls[1].resolve(speechResponse({ nextOffset: 10, done: true }));
  await settle();

  assert.equal(h.blockedShown(), true, "the tap is offered again");
  assert.equal(h.blockedButtons().length, 1);
  assert.deepEqual(h.readAloud.getQueue(), ["e2"], "the refused reply waits for the tap");
  assert.equal(h.player.getActiveEventId(), "", "nothing is playing");

  h.tapBlockedButton();
  await settle();
  assert.equal(h.blockedShown(), false);
  assert.equal(h.calls.length, 3, "the waiting reply's speech is requested for playback");
  h.calls[2].resolve(speechResponse({ nextOffset: 10, done: true }));
  await settle();
  assert.equal(h.player.getState(), PLAYER_STATES.PLAYING);
  h.audio.emit("ended");
  await settle();
  assert.equal(h.player.getState(), PLAYER_STATES.IDLE);
  h.dispose();
});

test("the blocked button is disabled during a recording and works again after it", async () => {
  const h = buildReadAloudHarness({ prefs: { "read-aloud": true }, requireTap: true });
  h.updateTranscript({ replies: ["e1"] });
  await settle();
  const button = h.blockedButtons()[0];
  assert.ok(button, "the blocked-sound button is on the page");
  assert.equal(button.disabled, false);

  h.doc.dispatch(RECORDING_START_EVENT, {});
  await settle();
  assert.equal(button.disabled, true, "the blocked button is disabled during a recording");
  assert.equal(h.blockedShown(), true, "the message stays while recording");

  // A disabled button does not play anything even inside a tap.
  h.tapBlockedButton();
  await settle();
  assert.deepEqual(h.requested(), [], "a disabled button starts nothing");
  assert.equal(h.blockedShown(), true);

  h.doc.dispatch(RECORDING_END_EVENT, {});
  await settle();
  assert.equal(button.disabled, false, "the blocked button works again after the recording");
  assert.deepEqual(h.requested(), [], "waiting replies still wait for the tap");
  assert.equal(h.blockedShown(), true);

  h.tapBlockedButton();
  await settle();
  assert.deepEqual(h.requested(), ["e1"], "the tap plays the waiting reply after the recording");
  assert.equal(h.blockedShown(), false);
  h.dispose();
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
  console.error(`${failed} of ${tests.length} read-aloud tests failed`);
  process.exit(1);
}
console.log(`all ${tests.length} read-aloud tests passed`);
