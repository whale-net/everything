// Browser-held voice preferences. A missing, unreadable or blocked value
// means off.

const memory = new Map();

function storage() {
  try {
    return globalThis.localStorage || null;
  } catch {
    return null;
  }
}

export function getPref(name) {
  if (memory.has(name)) return memory.get(name);
  const store = storage();
  if (!store) return false;
  try {
    return store.getItem(name) === "true";
  } catch {
    return false;
  }
}

export function setPref(name, value) {
  const on = Boolean(value);
  memory.set(name, on);
  const store = storage();
  if (!store) return;
  try {
    store.setItem(name, on ? "true" : "false");
  } catch {
    // A blocked or full store still keeps the value for this page.
  }
}
