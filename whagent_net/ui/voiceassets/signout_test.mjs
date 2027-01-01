import assert from "node:assert/strict";

import { AUDIO_DB_NAME, openAudioStore } from "./audio_store.js";
import {
  SIGNOUT_DELETE_TIMEOUT_MS,
  VOICE_SIGNOUT_MESSAGE,
  installVoiceSignOut,
} from "./signout.js";
import { createFakeIndexedDB } from "./fake_indexeddb.mjs";

function entryRows(idb) {
  const db = idb.databases.get(AUDIO_DB_NAME);
  if (!db) return new Map();
  const store = db.objectStores.get("entries");
  return store ? store.rows : new Map();
}

function delay(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor(predicate, timeoutMs = 2000) {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) {
      throw new Error("timed out waiting for condition");
    }
    await delay(2);
  }
}

function makeLogoutLink(href = "/logout") {
  const listeners = new Map();
  const el = {
    href,
    getAttribute(name) {
      return name === "href" ? href : null;
    },
    setAttribute(name, value) {
      if (name === "href") this.href = value;
    },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      if (listeners.has(type)) listeners.get(type).delete(fn);
    },
    click(overrides = {}) {
      const event = {
        defaultPrevented: false,
        button: 0,
        metaKey: false,
        ctrlKey: false,
        shiftKey: false,
        altKey: false,
        currentTarget: el,
        preventDefault() {
          this.defaultPrevented = true;
        },
        ...overrides,
      };
      for (const fn of listeners.get("click") || []) fn(event);
      return event;
    },
  };
  return el;
}

function makeDocument({ link, userKey = "" } = {}) {
  const docListeners = new Map();
  const state = {
    navigations: [],
    events: [],
    onNavigate: null,
  };
  const userKeyEl = userKey
    ? {
        getAttribute(name) {
          return name === "data-voice-user-key" ? userKey : null;
        },
        dataset: { voiceUserKey: userKey },
      }
    : null;
  const doc = {
    state,
    querySelectorAll() {
      return link ? [link] : [];
    },
    getElementsByTagName() {
      return link ? [link] : [];
    },
    querySelector() {
      return link || null;
    },
    getElementById(id) {
      return id === "voice-user-key" ? userKeyEl : null;
    },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, new Set());
      docListeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      if (docListeners.has(type)) docListeners.get(type).delete(fn);
    },
    dispatchEvent(event) {
      state.events.push(event.type);
      for (const fn of docListeners.get(event.type) || []) fn(event);
      return true;
    },
    defaultView: {
      location: {
        assign(href) {
          if (typeof state.onNavigate === "function") state.onNavigate(href);
          state.navigations.push(href);
        },
      },
    },
  };
  return doc;
}

class FakeBroadcastChannel {
  constructor(name) {
    this.name = name;
    this.listeners = new Set();
    FakeBroadcastChannel.channels.add(this);
  }

  addEventListener(type, fn) {
    if (type === "message") this.listeners.add(fn);
  }

  removeEventListener(type, fn) {
    if (type === "message") this.listeners.delete(fn);
  }

  postMessage(data) {
    FakeBroadcastChannel.posted.push({ name: this.name, data });
    for (const other of FakeBroadcastChannel.channels) {
      if (other === this || other.name !== this.name) continue;
      queueMicrotask(() => {
        for (const fn of [...other.listeners]) fn({ data });
        if (typeof other.onmessage === "function") other.onmessage({ data });
      });
    }
  }

  close() {
    FakeBroadcastChannel.channels.delete(this);
  }

  static reset() {
    FakeBroadcastChannel.channels = new Set();
    FakeBroadcastChannel.posted = [];
  }
}
FakeBroadcastChannel.reset();

function withFakeBroadcastChannel(fn) {
  const previous = globalThis.BroadcastChannel;
  globalThis.BroadcastChannel = FakeBroadcastChannel;
  FakeBroadcastChannel.reset();
  return Promise.resolve()
    .then(fn)
    .finally(() => {
      if (previous === undefined) delete globalThis.BroadcastChannel;
      else globalThis.BroadcastChannel = previous;
    });
}

const tests = [];
function test(name, fn) {
  tests.push({ name, fn });
}

test("sign-out deletes all stored audio before navigating and announces the clear", async () => {
  await withFakeBroadcastChannel(async () => {
    const idb = createFakeIndexedDB();
    const now = () => 1_000_000;
    const userKey = "https://issuer|alice";
    const store = openAudioStore({ userKey, now, indexedDB: idb });
    await store.put({
      kind: "recording",
      key: "r1",
      sessionId: "sess-1",
      blob: { type: "audio/webm", size: 16 },
      mimeType: "audio/webm",
    });
    await store.put({
      kind: "reply",
      key: "p1",
      sessionId: "sess-1",
      blob: { type: "audio/mpeg", size: 16 },
      mimeType: "audio/mpeg",
    });
    assert.equal(entryRows(idb).size, 2);

    const link = makeLogoutLink();
    const doc = makeDocument({ link, userKey });
    let rowsAtNavigation = -1;
    doc.state.onNavigate = () => {
      rowsAtNavigation = entryRows(idb).size;
    };

    const uninstall = installVoiceSignOut({
      doc,
      userKey,
      openStore: (opts) => openAudioStore({ ...opts, now, indexedDB: idb }),
      timeoutMs: 500,
    });
    try {
      link.click();
      await waitFor(() => doc.state.navigations.length === 1);

      assert.equal(doc.state.navigations[0], "/logout");
      assert.equal(rowsAtNavigation, 0, "audio must be gone before navigation starts");
      assert.equal(entryRows(idb).size, 0);

      const message = FakeBroadcastChannel.posted.find(
        (m) => m.data && m.data.type === VOICE_SIGNOUT_MESSAGE,
      );
      assert.ok(message, "sign-out must announce the clear to other tabs");
      assert.equal(message.data.userKey, userKey);
    } finally {
      uninstall();
    }
  });
});

test("sign-out still navigates when deleting stored audio hangs", async () => {
  await withFakeBroadcastChannel(async () => {
    assert.ok(
      SIGNOUT_DELETE_TIMEOUT_MS > 0 && SIGNOUT_DELETE_TIMEOUT_MS <= 5000,
      "timeout must be short enough to not trap the user",
    );
    let clearCalled = false;
    const link = makeLogoutLink();
    const doc = makeDocument({ link });
    const uninstall = installVoiceSignOut({
      doc,
      userKey: "https://issuer|alice",
      openStore: () => ({
        clearAll() {
          clearCalled = true;
          return new Promise(() => {});
        },
      }),
      timeoutMs: 15,
    });
    try {
      const started = Date.now();
      link.click();
      await waitFor(() => doc.state.navigations.length === 1);
      assert.equal(clearCalled, true);
      assert.equal(doc.state.navigations[0], "/logout");
      assert.ok(Date.now() - started < 1000, "navigation must not wait on a stuck store");
    } finally {
      uninstall();
    }
  });
});

test("another open tab receives the clear message and drops its audio", async () => {
  await withFakeBroadcastChannel(async () => {
    const userKey = "https://issuer|alice";
    const linkA = makeLogoutLink();
    const docA = makeDocument({ link: linkA, userKey });
    const linkB = makeLogoutLink();
    const docB = makeDocument({ link: linkB, userKey });

    const clearedByB = [];
    const uninstallA = installVoiceSignOut({
      doc: docA,
      userKey,
      openStore: () => ({ clearAll: async () => {} }),
      timeoutMs: 500,
    });
    const uninstallB = installVoiceSignOut({
      doc: docB,
      userKey,
      openStore: (opts) => ({
        clearAll: async () => {
          clearedByB.push(opts.userKey);
        },
      }),
      timeoutMs: 500,
    });
    try {
      linkA.click();
      await waitFor(() => clearedByB.includes(userKey));
      assert.deepEqual(clearedByB, [userKey]);
      assert.ok(
        docB.state.events.includes("voice:audio-clear"),
        "other tab must be told audio was cleared",
      );
      assert.equal(docB.state.navigations.length, 0, "other tab must not navigate");
    } finally {
      uninstallA();
      uninstallB();
    }
  });
});

test("sign-out reads the user key exposed by the layout", async () => {
  await withFakeBroadcastChannel(async () => {
    const link = makeLogoutLink();
    const doc = makeDocument({ link, userKey: "https://issuer|from-layout" });
    const seenKeys = [];
    const uninstall = installVoiceSignOut({
      doc,
      openStore: (opts) => ({
        clearAll: async () => {
          seenKeys.push(opts.userKey);
        },
      }),
      timeoutMs: 500,
    });
    try {
      link.click();
      await waitFor(() => doc.state.navigations.length === 1);
      assert.deepEqual(seenKeys, ["https://issuer|from-layout"]);
    } finally {
      uninstall();
    }
  });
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
  console.error(`${failed} of ${tests.length} signout tests failed`);
  process.exit(1);
}
console.log(`all ${tests.length} signout tests passed`);
