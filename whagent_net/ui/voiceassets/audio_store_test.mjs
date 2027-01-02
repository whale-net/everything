import assert from "node:assert/strict";

import {
  AUDIO_DB_NAME,
  AUDIO_TTL_MS,
  openAudioStore,
} from "./audio_store.js";
import { createFakeIndexedDB } from "./fake_indexeddb.mjs";

const HOUR = 60 * 60 * 1000;
const MINUTE = 60 * 1000;

function makeClock(start = 1_000_000) {
  const clock = { ms: start };
  return {
    now: () => clock.ms,
    advance(ms) {
      clock.ms += ms;
    },
  };
}

function blobOf(type, size = 16) {
  return { type, size };
}

function entryRows(idb) {
  const db = idb.databases.get(AUDIO_DB_NAME);
  if (!db) return new Map();
  const store = db.objectStores.get("entries");
  return store ? store.rows : new Map();
}

function ownerRow(idb) {
  const db = idb.databases.get(AUDIO_DB_NAME);
  if (!db) return undefined;
  const store = db.objectStores.get("meta");
  return store ? store.rows.get("owner") : undefined;
}

const tests = [];
function test(name, fn) {
  tests.push({ name, fn });
}

test("an item is returned at 23h59m and not at 24h, and the expired read deletes it", async () => {
  const idb = createFakeIndexedDB();
  const clock = makeClock();
  const store = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: idb,
  });
  assert.equal(store.persistent, true);

  await store.put({
    kind: "recording",
    key: "take-1",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });

  clock.advance(24 * HOUR - MINUTE);
  const kept = await store.get("recording", "take-1");
  assert.ok(kept, "item must still be returned at 23h59m");
  assert.equal(kept.kind, "recording");
  assert.equal(kept.key, "take-1");
  assert.equal(kept.sessionId, "sess-1");
  assert.equal(kept.mimeType, "audio/webm");
  assert.equal(entryRows(idb).size, 1);

  clock.advance(MINUTE);
  const expired = await store.get("recording", "take-1");
  assert.equal(expired, null, "item must not be returned at 24h");
  assert.equal(entryRows(idb).size, 0, "expired read must delete the item");
});

test("purgeExpired removes entries of every kind once they are 24h old", async () => {
  const idb = createFakeIndexedDB();
  const clock = makeClock();
  const store = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: idb,
  });

  await store.put({
    kind: "recording",
    key: "r1",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });
  await store.put({
    kind: "reply",
    key: "p1",
    sessionId: "sess-1",
    blob: blobOf("audio/mpeg"),
    mimeType: "audio/mpeg",
  });

  clock.advance(AUDIO_TTL_MS - 1);
  assert.equal(await store.purgeExpired(), 0, "nothing expires before 24h");
  assert.equal(entryRows(idb).size, 2);

  clock.advance(1);
  assert.equal(await store.purgeExpired(), 2, "both kinds expire at 24h");
  assert.equal(entryRows(idb).size, 0);
  assert.equal(await store.get("recording", "r1"), null);
  assert.equal(await store.get("reply", "p1"), null);
});

test("writing an item again does not extend its life", async () => {
  const idb = createFakeIndexedDB();
  const clock = makeClock();
  const store = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: idb,
  });

  await store.put({
    kind: "recording",
    key: "take-1",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });

  clock.advance(12 * HOUR);
  await store.put({
    kind: "recording",
    key: "take-1",
    sessionId: "sess-1",
    blob: blobOf("audio/webm", 32),
    mimeType: "audio/webm",
  });

  clock.advance(12 * HOUR);
  assert.equal(
    await store.get("recording", "take-1"),
    null,
    "rewrite must not reset the 24h lifetime",
  );
  assert.equal(entryRows(idb).size, 0);
});

test("clearAll empties every kind", async () => {
  const idb = createFakeIndexedDB();
  const clock = makeClock();
  const store = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: idb,
  });

  await store.put({
    kind: "recording",
    key: "r1",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });
  await store.put({
    kind: "reply",
    key: "p1",
    sessionId: "sess-1",
    blob: blobOf("audio/mpeg"),
    mimeType: "audio/mpeg",
  });
  await store.put({
    kind: "reply",
    key: "p2",
    sessionId: "sess-2",
    blob: blobOf("audio/mpeg"),
    mimeType: "audio/mpeg",
  });
  assert.equal(entryRows(idb).size, 3);

  await store.clearAll();
  assert.equal(entryRows(idb).size, 0);
  assert.deepEqual(await store.list("recording", "sess-1"), []);
  assert.deepEqual(await store.list("reply", "sess-1"), []);
  assert.deepEqual(await store.list("reply", "sess-2"), []);
  assert.equal(await store.get("recording", "r1"), null);
  assert.equal(await store.get("reply", "p1"), null);
});

test("opening as another user returns nothing and leaves nothing stored", async () => {
  const idb = createFakeIndexedDB();
  const clock = makeClock();

  const alice = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: idb,
  });
  await alice.put({
    kind: "recording",
    key: "secret",
    sessionId: "sess-alice",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });
  assert.equal(entryRows(idb).size, 1);
  assert.equal(ownerRow(idb).userKey, "https://issuer|alice");

  const bob = openAudioStore({
    userKey: "https://issuer|bob",
    now: clock.now,
    indexedDB: idb,
  });
  assert.equal(await bob.get("recording", "secret"), null);
  assert.deepEqual(await bob.list("recording", "sess-alice"), []);
  assert.equal(entryRows(idb).size, 0, "previous user's audio must be gone");
  assert.equal(ownerRow(idb).userKey, "https://issuer|bob");
});

test("list filters by kind and session and deletes entries found expired", async () => {
  const idb = createFakeIndexedDB();
  const clock = makeClock();
  const store = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: idb,
  });

  await store.put({
    kind: "recording",
    key: "a",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });
  clock.advance(MINUTE);
  await store.put({
    kind: "recording",
    key: "b",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });
  await store.put({
    kind: "recording",
    key: "c",
    sessionId: "sess-2",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });
  await store.put({
    kind: "reply",
    key: "d",
    sessionId: "sess-1",
    blob: blobOf("audio/mpeg"),
    mimeType: "audio/mpeg",
  });

  const listed = await store.list("recording", "sess-1");
  assert.deepEqual(
    listed.map((e) => e.key),
    ["a", "b"],
  );

  // "a" is one minute older than "b", so it expires first.
  clock.advance(7 * MINUTE);
  clock.advance(24 * HOUR - 8 * MINUTE);
  const afterOneExpires = await store.list("recording", "sess-1");
  assert.deepEqual(
    afterOneExpires.map((e) => e.key),
    ["b"],
  );
  assert.equal(entryRows(idb).has("recording\u0000a"), false, "expired item deleted from store");
});

test("without IndexedDB the store reports memory-only and still works for the page's life", async () => {
  const clock = makeClock();
  const store = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: null,
  });
  assert.equal(store.persistent, false);

  await store.put({
    kind: "recording",
    key: "mem-1",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });
  const got = await store.get("recording", "mem-1");
  assert.ok(got);
  assert.equal(got.key, "mem-1");

  await store.clearAll();
  assert.equal(await store.get("recording", "mem-1"), null);
});

test("an optional meta object round-trips beside the audio for reply entries", async () => {
  const idb = createFakeIndexedDB();
  const clock = makeClock();
  const store = openAudioStore({
    userKey: "https://issuer|alice",
    now: clock.now,
    indexedDB: idb,
  });

  await store.put({
    kind: "reply",
    key: "event-1:0",
    sessionId: "sess-1",
    blob: blobOf("audio/mpeg"),
    mimeType: "audio/mpeg",
    meta: { nextOffset: 10, done: false },
  });
  await store.put({
    kind: "recording",
    key: "take-1",
    sessionId: "sess-1",
    blob: blobOf("audio/webm"),
    mimeType: "audio/webm",
  });

  const reply = await store.get("reply", "event-1:0");
  assert.deepEqual(reply.meta, { nextOffset: 10, done: false });
  const recording = await store.get("recording", "take-1");
  assert.equal(recording.meta, undefined, "recording entries are unchanged");

  clock.advance(12 * HOUR);
  await store.put({
    kind: "reply",
    key: "event-1:0",
    sessionId: "sess-1",
    blob: blobOf("audio/mpeg", 32),
    mimeType: "audio/mpeg",
    meta: { nextOffset: 20, done: true },
  });
  const rewritten = await store.get("reply", "event-1:0");
  assert.deepEqual(rewritten.meta, { nextOffset: 20, done: true });

  clock.advance(12 * HOUR);
  assert.equal(await store.get("reply", "event-1:0"), null, "meta follows the audio expiry");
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
  console.error(`${failed} of ${tests.length} audio_store tests failed`);
  process.exit(1);
}
console.log(`all ${tests.length} audio_store tests passed`);
