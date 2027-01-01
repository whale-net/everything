// Sign-out hook for browser-held audio. Loaded on every page from
// components/layout.templ: clicking the /logout link deletes all stored
// audio before navigating, bounded by a short timeout so a stuck IndexedDB
// cannot trap the user, and tells other open tabs to drop audio held in
// memory.

import { VOICE_AUDIO_CHANNEL, openAudioStore } from "./audio_store.js";

export const SIGNOUT_DELETE_TIMEOUT_MS = 2000;
export const VOICE_SIGNOUT_CHANNEL = VOICE_AUDIO_CHANNEL;
export const VOICE_SIGNOUT_MESSAGE = "voice-audio-clear";

function readHref(element) {
  if (!element) return "";
  if (typeof element.getAttribute === "function") {
    const value = element.getAttribute("href");
    if (typeof value === "string" && value !== "") return value;
  }
  if (typeof element.href === "string") return element.href;
  return "";
}

function isLogoutHref(href) {
  if (typeof href !== "string" || href === "") return false;
  try {
    const url = new URL(href, "http://voiceassets.invalid");
    return url.pathname === "/logout" || url.pathname.endsWith("/logout");
  } catch {
    const path = href.split("#")[0].split("?")[0].replace(/\/+$/, "");
    return path === "/logout" || path.endsWith("/logout");
  }
}

function findLogoutLinks(doc) {
  const seen = new Set();
  const out = [];
  const add = (element) => {
    if (!element || seen.has(element)) return;
    if (!isLogoutHref(readHref(element))) return;
    seen.add(element);
    out.push(element);
  };

  if (typeof doc.querySelectorAll === "function") {
    for (const selector of ['a[href="/logout"]', "a[href]", "a"]) {
      let list;
      try {
        list = doc.querySelectorAll(selector);
      } catch {
        list = null;
      }
      if (!list) continue;
      const length = typeof list.length === "number" ? list.length : 0;
      for (let i = 0; i < length; i += 1) add(list[i]);
    }
  }

  if (typeof doc.getElementsByTagName === "function") {
    let list;
    try {
      list = doc.getElementsByTagName("a");
    } catch {
      list = null;
    }
    if (list) {
      const length = typeof list.length === "number" ? list.length : 0;
      for (let i = 0; i < length; i += 1) add(list[i]);
    }
  }

  if (out.length === 0 && typeof doc.querySelector === "function") {
    try {
      add(doc.querySelector('a[href="/logout"]'));
    } catch {
      // ignore
    }
  }

  return out;
}

function readLayoutUserKey(doc) {
  if (!doc || typeof doc.getElementById !== "function") return "";
  let element;
  try {
    element = doc.getElementById("voice-user-key");
  } catch {
    return "";
  }
  if (!element) return "";
  if (typeof element.getAttribute === "function") {
    const value = element.getAttribute("data-voice-user-key");
    if (typeof value === "string") return value;
  }
  if (element.dataset && typeof element.dataset.voiceUserKey === "string") {
    return element.dataset.voiceUserKey;
  }
  return "";
}

function navigateTo(doc, href) {
  const view = doc && doc.defaultView;
  const location = (view && view.location) || (doc && doc.location);
  if (!location) return;
  if (typeof location.assign === "function") {
    try {
      location.assign(href);
      return;
    } catch {
      // fall through to href assignment
    }
  }
  try {
    location.href = href;
  } catch {
    // navigation is best-effort when the document is a test double
  }
}

/**
 * Install the sign-out click hook on the layout's /logout link.
 *
 * @param {object} [options]
 * @param {Document} [options.doc]
 * @param {string} [options.userKey]     value exposed by the layout
 * @param {typeof openAudioStore} [options.openStore]
 * @param {string} [options.channelName]
 * @param {number} [options.timeoutMs]
 * @returns {() => void} uninstall callback
 */
export function installVoiceSignOut({
  doc = globalThis.document,
  userKey = "",
  openStore = openAudioStore,
  channelName = VOICE_AUDIO_CHANNEL,
  timeoutMs = SIGNOUT_DELETE_TIMEOUT_MS,
} = {}) {
  if (!doc) return () => {};

  const resolvedUserKey = userKey || readLayoutUserKey(doc);
  const links = findLogoutLinks(doc);
  let channel = null;
  if (typeof globalThis.BroadcastChannel === "function") {
    try {
      channel = new globalThis.BroadcastChannel(channelName);
    } catch {
      channel = null;
    }
  }

  let disposed = false;
  let signingOut = false;

  function clearStoredAudio() {
    let clearing;
    try {
      const store = openStore({ userKey: resolvedUserKey });
      clearing =
        store && typeof store.clearAll === "function"
          ? Promise.resolve(store.clearAll())
          : Promise.resolve();
    } catch {
      clearing = Promise.resolve();
    }
    let timer = null;
    const timeout = new Promise((resolve) => {
      timer = setTimeout(resolve, Math.max(0, timeoutMs));
      if (timer && typeof timer.unref === "function") timer.unref();
    });
    return Promise.race([clearing.catch(() => {}), timeout]).finally(() => {
      if (timer) clearTimeout(timer);
    });
  }

  function postClearBroadcast() {
    if (!channel) return;
    try {
      channel.postMessage({ type: VOICE_SIGNOUT_MESSAGE, userKey: resolvedUserKey });
    } catch {
      // ignore
    }
  }

  function onChannelMessage(event) {
    const data = event && event.data;
    if (!data || data.type !== VOICE_SIGNOUT_MESSAGE) return;
    const targetKey = typeof data.userKey === "string" ? data.userKey : resolvedUserKey;
    try {
      const store = openStore({ userKey: targetKey });
      if (store && typeof store.clearAll === "function") {
        Promise.resolve(store.clearAll()).catch(() => {});
      }
    } catch {
      // ignore
    }
    if (typeof doc.dispatchEvent === "function") {
      try {
        const detail = { userKey: targetKey };
        const eventToDispatch =
          typeof globalThis.CustomEvent === "function"
            ? new globalThis.CustomEvent("voice:audio-clear", { detail })
            : { type: "voice:audio-clear", detail };
        doc.dispatchEvent(eventToDispatch);
      } catch {
        // ignore
      }
    }
  }

  if (channel) {
    try {
      if (typeof channel.addEventListener === "function") {
        channel.addEventListener("message", onChannelMessage);
      } else {
        channel.onmessage = onChannelMessage;
      }
    } catch {
      // ignore
    }
  }

  function onClick(event) {
    if (
      event &&
      (event.defaultPrevented ||
        event.button > 0 ||
        event.metaKey ||
        event.ctrlKey ||
        event.shiftKey ||
        event.altKey)
    ) {
      return;
    }
    const link = event && event.currentTarget;
    const href = readHref(link) || "/logout";
    if (event && typeof event.preventDefault === "function") event.preventDefault();
    if (signingOut) return;
    signingOut = true;
    clearStoredAudio()
      .then(() => {
        postClearBroadcast();
        navigateTo(doc, href);
      })
      .catch(() => {
        postClearBroadcast();
        navigateTo(doc, href);
      });
  }

  for (const link of links) {
    if (link && typeof link.addEventListener === "function") {
      link.addEventListener("click", onClick);
    }
  }

  return function uninstall() {
    if (disposed) return;
    disposed = true;
    for (const link of links) {
      try {
        if (link && typeof link.removeEventListener === "function") {
          link.removeEventListener("click", onClick);
        }
      } catch {
        // ignore
      }
    }
    if (channel) {
      try {
        if (typeof channel.removeEventListener === "function") {
          channel.removeEventListener("message", onChannelMessage);
        } else {
          channel.onmessage = null;
        }
      } catch {
        // ignore
      }
      try {
        if (typeof channel.close === "function") channel.close();
      } catch {
        // ignore
      }
    }
  };
}

function autoInstall() {
  if (typeof globalThis.document === "undefined") return;
  const doc = globalThis.document;
  const userKey = readLayoutUserKey(doc);
  if (userKey !== "") {
    try {
      openAudioStore({ userKey });
    } catch {
      // ignore
    }
  }
  installVoiceSignOut({ doc, userKey });
}

if (typeof globalThis.document !== "undefined") {
  autoInstall();
}
