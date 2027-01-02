// IndexedDB-backed browser audio store: 24-hour expiry, one owner per
// signed-in user, open `kind` names ("recording" now, "reply" later).

export const AUDIO_DB_NAME = "whagent-voice";
export const AUDIO_TTL_MS = 24 * 60 * 60 * 1000;
export const VOICE_AUDIO_CHANNEL = "whagent-voice-audio";
export const AUDIO_PURGE_INTERVAL_MS = 5 * 60 * 1000;

const ENTRIES_STORE = "entries";
const META_STORE = "meta";
const OWNER_KEY = "owner";

const memory = {
  owner: null,
  ownerSet: false,
  entries: new Map(),
};

const scheduledPurgeUsers = new Set();

/**
 * @typedef {object} AudioStoreEntry
 * @property {string} kind        open kind name, e.g. "recording" or "reply"
 * @property {string} key         caller-chosen key within a kind
 * @property {string} sessionId   session the audio belongs to
 * @property {Blob} blob          the audio bytes
 * @property {string} mimeType    audio MIME type of the blob
 * @property {object} [meta]      optional small caller metadata kept beside the audio
 */

function entryID(kind, key) {
  return `${kind}\u0000${key}`;
}

function isExpired(createdAt, nowMs) {
  if (typeof createdAt !== "number" || !Number.isFinite(createdAt)) return true;
  return nowMs - createdAt >= AUDIO_TTL_MS;
}

function normalizeMeta(meta) {
  if (!meta || typeof meta !== "object" || Array.isArray(meta)) return undefined;
  return { ...meta };
}

function recordFields(entry, createdAt) {
  const fields = {
    kind: entry.kind,
    key: entry.key,
    sessionId: entry.sessionId,
    blob: entry.blob,
    mimeType: normalizeMimeType(entry),
    createdAt,
  };
  const meta = normalizeMeta(entry.meta);
  if (meta !== undefined) fields.meta = meta;
  return fields;
}

function publicEntry(record) {
  const entry = {
    kind: record.kind,
    key: record.key,
    sessionId: record.sessionId,
    blob: record.blob,
    mimeType: record.mimeType,
    createdAt: record.createdAt,
  };
  const meta = normalizeMeta(record.meta);
  if (meta !== undefined) entry.meta = meta;
  return entry;
}

function normalizeMimeType(entry) {
  if (typeof entry.mimeType === "string" && entry.mimeType !== "") return entry.mimeType;
  if (entry.blob && typeof entry.blob.type === "string") return entry.blob.type;
  return "";
}

function initMemoryOwner(userKey) {
  if (!memory.ownerSet || memory.owner !== userKey) {
    memory.entries.clear();
    memory.owner = userKey;
    memory.ownerSet = true;
  }
}

function memoryPut(userKey, entry, now) {
  initMemoryOwner(userKey);
  const id = entryID(entry.kind, entry.key);
  const existing = memory.entries.get(id);
  const createdAt = existing && typeof existing.createdAt === "number" ? existing.createdAt : now();
  memory.entries.set(id, { id, ...recordFields(entry, createdAt) });
}

function memoryGet(userKey, kind, key, now) {
  initMemoryOwner(userKey);
  const id = entryID(kind, key);
  const record = memory.entries.get(id);
  if (!record) return null;
  if (isExpired(record.createdAt, now())) {
    memory.entries.delete(id);
    return null;
  }
  return publicEntry(record);
}

function memoryList(userKey, kind, sessionId, now) {
  initMemoryOwner(userKey);
  const nowMs = now();
  const out = [];
  for (const [id, record] of memory.entries) {
    if (isExpired(record.createdAt, nowMs)) {
      memory.entries.delete(id);
      continue;
    }
    if (record.kind === kind && record.sessionId === sessionId) out.push(publicEntry(record));
  }
  out.sort((a, b) => a.createdAt - b.createdAt);
  return out;
}

function memoryRemove(userKey, kind, key) {
  initMemoryOwner(userKey);
  memory.entries.delete(entryID(kind, key));
}

function memoryPurgeExpired(userKey, now) {
  initMemoryOwner(userKey);
  const nowMs = now();
  let removed = 0;
  for (const [id, record] of memory.entries) {
    if (isExpired(record.createdAt, nowMs)) {
      memory.entries.delete(id);
      removed += 1;
    }
  }
  return removed;
}

function memoryClearAll(userKey) {
  initMemoryOwner(userKey);
  memory.entries.clear();
}

function hasObjectStore(db, name) {
  const names = db.objectStoreNames;
  if (!names) return false;
  if (typeof names.contains === "function") return names.contains(name);
  if (typeof names.includes === "function") return names.includes(name);
  return Array.from(names).includes(name);
}

function openDatabase(factory) {
  return new Promise((resolve, reject) => {
    let request;
    try {
      request = factory.open(AUDIO_DB_NAME, 1);
    } catch (err) {
      reject(err);
      return;
    }
    request.onupgradeneeded = () => {
      const db = request.result;
      if (!hasObjectStore(db, ENTRIES_STORE)) {
        db.createObjectStore(ENTRIES_STORE, { keyPath: "id" });
      }
      if (!hasObjectStore(db, META_STORE)) {
        db.createObjectStore(META_STORE, { keyPath: "key" });
      }
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error || new Error("indexedDB open failed"));
  });
}

function runStoreRequest(db, storeName, mode, operation) {
  return new Promise((resolve, reject) => {
    let transaction;
    let store;
    let request;
    try {
      transaction = db.transaction(storeName, mode);
      store = transaction.objectStore(storeName);
      request = operation(store);
    } catch (err) {
      reject(err);
      return;
    }
    if (!request) {
      resolve(undefined);
      return;
    }
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error || new Error(`indexedDB ${storeName} request failed`));
  });
}

function getAllRecords(db, storeName) {
  const transaction = db.transaction(storeName, "readonly");
  const store = transaction.objectStore(storeName);
  if (typeof store.getAll === "function") {
    return new Promise((resolve, reject) => {
      const request = store.getAll();
      request.onsuccess = () => resolve(Array.from(request.result || []));
      request.onerror = () => reject(request.error || new Error(`indexedDB ${storeName} getAll failed`));
    });
  }
  return new Promise((resolve, reject) => {
    const items = [];
    const request = store.openCursor();
    request.onsuccess = () => {
      const cursor = request.result;
      if (!cursor) {
        resolve(items);
        return;
      }
      items.push(cursor.value);
      cursor.continue();
    };
    request.onerror = () => reject(request.error || new Error(`indexedDB ${storeName} cursor failed`));
  });
}

async function reconcileIdbOwner(db, userKey) {
  const owner = await runStoreRequest(db, META_STORE, "readonly", (store) => store.get(OWNER_KEY));
  if (owner && owner.userKey === userKey) return;
  await runStoreRequest(db, ENTRIES_STORE, "readwrite", (store) => store.clear());
  await runStoreRequest(db, META_STORE, "readwrite", (store) => store.put({ key: OWNER_KEY, userKey }));
}

async function idbPut(db, entry, now) {
  const id = entryID(entry.kind, entry.key);
  const existing = await runStoreRequest(db, ENTRIES_STORE, "readonly", (store) => store.get(id));
  const createdAt = existing && typeof existing.createdAt === "number" ? existing.createdAt : now();
  await runStoreRequest(db, ENTRIES_STORE, "readwrite", (store) =>
    store.put({ id, ...recordFields(entry, createdAt) }),
  );
}

async function idbGet(db, kind, key, now) {
  const id = entryID(kind, key);
  const record = await runStoreRequest(db, ENTRIES_STORE, "readonly", (store) => store.get(id));
  if (!record) return null;
  if (isExpired(record.createdAt, now())) {
    await runStoreRequest(db, ENTRIES_STORE, "readwrite", (store) => store.delete(id));
    return null;
  }
  return publicEntry(record);
}

async function idbList(db, kind, sessionId, now) {
  const nowMs = now();
  const records = await getAllRecords(db, ENTRIES_STORE);
  const out = [];
  for (const record of records) {
    if (!record) continue;
    if (isExpired(record.createdAt, nowMs)) {
      await runStoreRequest(db, ENTRIES_STORE, "readwrite", (store) => store.delete(record.id));
      continue;
    }
    if (record.kind === kind && record.sessionId === sessionId) out.push(publicEntry(record));
  }
  out.sort((a, b) => a.createdAt - b.createdAt);
  return out;
}

function idbRemove(db, kind, key) {
  return runStoreRequest(db, ENTRIES_STORE, "readwrite", (store) => store.delete(entryID(kind, key)));
}

async function idbPurgeExpired(db, now) {
  const nowMs = now();
  const records = await getAllRecords(db, ENTRIES_STORE);
  let removed = 0;
  for (const record of records) {
    if (!record) continue;
    if (isExpired(record.createdAt, nowMs)) {
      await runStoreRequest(db, ENTRIES_STORE, "readwrite", (store) => store.delete(record.id));
      removed += 1;
    }
  }
  return removed;
}

function idbClearAll(db) {
  return runStoreRequest(db, ENTRIES_STORE, "readwrite", (store) => store.clear());
}

/**
 * Open the audio store for one signed-in user.
 *
 * @param {object} options
 * @param {string} options.userKey          signed-in operator's issuer + subject
 * @param {() => number} [options.now]      clock returning ms since epoch
 * @param {IDBFactory} [options.indexedDB]  IndexedDB factory
 * @returns {{
 *   persistent: boolean,
 *   put: (entry: AudioStoreEntry) => Promise<void>,
 *   get: (kind: string, key: string) => Promise<AudioStoreEntry | null>,
 *   list: (kind: string, sessionId: string) => Promise<AudioStoreEntry[]>,
 *   remove: (kind: string, key: string) => Promise<void>,
 *   purgeExpired: () => Promise<number>,
 *   clearAll: () => Promise<void>,
 * }}
 */
export function openAudioStore(options = {}) {
  const userKey = options.userKey == null ? "" : String(options.userKey);
  const now = typeof options.now === "function" ? options.now : Date.now;
  const factory = Object.prototype.hasOwnProperty.call(options, "indexedDB")
    ? options.indexedDB
    : globalThis.indexedDB;
  const canPersist = Boolean(factory && typeof factory.open === "function");

  let usingMemory = !canPersist;
  let ready = null;
  if (usingMemory) initMemoryOwner(userKey);

  function readyDB() {
    if (usingMemory) return Promise.resolve(null);
    if (!ready) {
      ready = openDatabase(factory)
        .then(async (db) => {
          await reconcileIdbOwner(db, userKey);
          return db;
        })
        .catch(() => {
          usingMemory = true;
          api.persistent = false;
          initMemoryOwner(userKey);
          return null;
        });
    }
    return ready;
  }

  function run(persistentOp, memoryOp) {
    return readyDB().then((db) => {
      if (usingMemory || !db) {
        initMemoryOwner(userKey);
        return memoryOp();
      }
      return persistentOp(db);
    });
  }

  function requireEntry(entry) {
    if (!entry || typeof entry.kind !== "string" || typeof entry.key !== "string") {
      throw new TypeError("voiceassets: put requires an entry with string kind and key");
    }
  }

  const api = {
    persistent: canPersist,

    put(entry) {
      requireEntry(entry);
      return run(
        (db) => idbPut(db, entry, now),
        () => memoryPut(userKey, entry, now),
      );
    },

    get(kind, key) {
      return run(
        (db) => idbGet(db, kind, key, now),
        () => memoryGet(userKey, kind, key, now),
      );
    },

    list(kind, sessionId) {
      return run(
        (db) => idbList(db, kind, sessionId, now),
        () => memoryList(userKey, kind, sessionId, now),
      );
    },

    remove(kind, key) {
      return run(
        (db) => idbRemove(db, kind, key),
        () => memoryRemove(userKey, kind, key),
      );
    },

    purgeExpired() {
      return run(
        (db) => idbPurgeExpired(db, now),
        () => memoryPurgeExpired(userKey, now),
      );
    },

    clearAll() {
      return run(
        (db) => idbClearAll(db),
        () => memoryClearAll(userKey),
      );
    },
  };

  // In the browser, purge on page load and while the page stays open.
  if (
    userKey !== "" &&
    typeof globalThis.document !== "undefined" &&
    typeof globalThis.setInterval === "function" &&
    !scheduledPurgeUsers.has(userKey)
  ) {
    scheduledPurgeUsers.add(userKey);
    api.purgeExpired().catch(() => {});
    const timer = globalThis.setInterval(() => {
      api.purgeExpired().catch(() => {});
    }, AUDIO_PURGE_INTERVAL_MS);
    if (timer && typeof timer.unref === "function") timer.unref();
  }

  return api;
}
