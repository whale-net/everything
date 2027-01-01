// Minimal in-memory IndexedDB factory for Node tests. Covers the subset
// audio_store.js uses: open/upgrade, one-store transactions, and
// get/put/delete/clear/getAll on object stores.

function clone(value) {
  if (value === null || typeof value !== "object") return value;
  if (typeof structuredClone === "function") {
    try {
      return structuredClone(value);
    } catch {
      // Blob-likes that structuredClone rejects fall back to a shallow copy.
    }
  }
  return { ...value };
}

function makeRequest(run) {
  const req = {
    result: undefined,
    error: null,
    onsuccess: null,
    onerror: null,
  };
  queueMicrotask(() => {
    try {
      req.result = run();
      if (typeof req.onsuccess === "function") req.onsuccess({ target: req });
    } catch (err) {
      req.error = err;
      if (typeof req.onerror === "function") req.onerror({ target: req });
    }
  });
  return req;
}

export function createFakeIndexedDB() {
  const databases = new Map();

  function createDatabase(record) {
    const names = {
      contains: (storeName) => record.objectStores.has(storeName),
      includes: (storeName) => record.objectStores.has(storeName),
      get length() {
        return record.objectStores.size;
      },
      [Symbol.iterator]: () => record.objectStores.keys(),
    };
    return {
      objectStoreNames: names,
      createObjectStore(storeName, options = {}) {
        record.objectStores.set(storeName, {
          keyPath: options.keyPath || null,
          rows: new Map(),
        });
        return { name: storeName };
      },
      transaction(storeName) {
        return {
          objectStore(name) {
            const store = record.objectStores.get(name);
            if (!store) throw new Error(`object store ${name} not found`);
            return {
              get(key) {
                return makeRequest(() => {
                  const value = store.rows.get(key);
                  return value === undefined ? undefined : clone(value);
                });
              },
              put(value) {
                return makeRequest(() => {
                  const key = store.keyPath ? value[store.keyPath] : value;
                  store.rows.set(key, clone(value));
                  return key;
                });
              },
              delete(key) {
                return makeRequest(() => {
                  store.rows.delete(key);
                  return undefined;
                });
              },
              clear() {
                return makeRequest(() => {
                  store.rows.clear();
                  return undefined;
                });
              },
              getAll() {
                return makeRequest(() => Array.from(store.rows.values()).map(clone));
              },
            };
          },
        };
      },
      close() {},
    };
  }

  return {
    databases,
    open(name) {
      const req = {
        result: undefined,
        error: null,
        onsuccess: null,
        onerror: null,
        onupgradeneeded: null,
      };
      queueMicrotask(() => {
        let record = databases.get(name);
        const created = !record;
        if (created) {
          record = { objectStores: new Map() };
          databases.set(name, record);
        }
        req.result = createDatabase(record);
        try {
          if (created && typeof req.onupgradeneeded === "function") {
            req.onupgradeneeded({ target: req });
          }
          if (typeof req.onsuccess === "function") req.onsuccess({ target: req });
        } catch (err) {
          req.error = err;
          if (typeof req.onerror === "function") req.onerror({ target: req });
        }
      });
      return req;
    },
  };
}
