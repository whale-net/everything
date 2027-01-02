// Browser playback for reading stored replies aloud on the session page.
// The audio element, fetch and clock are supplied by the caller so Node
// tests can drive every state without a DOM.

import { openAudioStore } from "./audio_store.js";

export const PLAYER_STATES = Object.freeze({
  IDLE: "idle",
  LOADING: "loading",
  PLAYING: "playing",
});

export const PLAYBACK_OUTCOMES = Object.freeze({
  FINISHED: "finished",
  STOPPED: "stopped",
  FAILED: "failed",
  BLOCKED: "blocked",
});

// Short silent WAV data URL used to unlock the audio element inside a tap.
export const AUDIO_UNLOCK_DATA_URL =
  "data:audio/wav;base64,UklGRkQDAABXQVZFZm10IBAAAAABAAEAQB8AAIA+AAACABAAZGF0YSADAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==";

export const REPLY_PLAY_SELECTOR = "[data-reply-play]";
export const RECORDING_START_EVENT = "voice:recording-start";
export const RECORDING_END_EVENT = "voice:recording-end";
export const REPLY_PART_TIMEOUT_MS = 60 * 1000;

const REPLY_STORE_KIND = "reply";
const AUDIO_CLEAR_EVENT = "voice:audio-clear";

const REPLY_FAILURE_SELECTOR = "[data-reply-failure]";
const REPLY_RETRY_SELECTOR = "[data-reply-retry]";
const FAILURE_TEMPLATE_SELECTOR = "[data-reply-failure-template]";
const PLAY_LABEL = "Read this reply aloud";
const STOP_LABEL = "Stop reading";
const PLAY_TEXT = "Read aloud";
const STOP_TEXT = "Stop reading";
const FAILED_MESSAGE = "Could not be read aloud.";
const FAILURE_TEXT = "Could not be read aloud";
const SIGNIN_MESSAGE =
  "You were redirected to sign in. Sign in again, then try again.";

function hasOwn(object, key) {
  return Object.prototype.hasOwnProperty.call(object, key);
}

function isNotAllowedError(error) {
  return Boolean(error && error.name === "NotAllowedError");
}

function replySpeechUrl(sessionId, eventId) {
  return `/sessions/${encodeURIComponent(sessionId)}/replies/${encodeURIComponent(eventId)}/speech`;
}

function replyPartKey(eventId, offset) {
  return `${eventId}:${offset}`;
}

function storeOpID(kind, key) {
  return `${kind}\u0000${key}`;
}

function readDocumentUserKey(doc) {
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

function headerValue(response, name) {
  const headers = response && response.headers;
  if (!headers) return "";
  if (typeof headers.get === "function") return headers.get(name) || "";
  if (hasOwn(headers, name)) return String(headers[name]);
  const lower = name.toLowerCase();
  for (const key of Object.keys(headers)) {
    if (key.toLowerCase() === lower) return String(headers[key]);
  }
  return "";
}

function isSignInRedirect(response) {
  if (!response) return false;
  const contentType = headerValue(response, "content-type");
  if (/text\/html/i.test(String(contentType))) return true;
  const url = String(response.url || "");
  if (!url) return false;
  return /(^|\/)(auth\/)?(login|signin|sign-in)(\/|\?|$)/i.test(url);
}

function parseNextOffset(response) {
  const raw = headerValue(response, "X-Speech-Next-Offset").trim();
  if (raw === "") return null;
  const value = Number(raw);
  if (!Number.isFinite(value) || value < 0 || !Number.isInteger(value)) return null;
  return value;
}

function parseDone(response) {
  return headerValue(response, "X-Speech-Done").trim().toLowerCase() === "true";
}

// readErrorDetail reads the route's {"error": "<plain sentence>"} body.
async function readErrorDetail(response) {
  if (!response) return "";
  try {
    if (typeof response.json === "function") {
      const data = await response.json();
      if (data && typeof data.error === "string") return data.error.trim();
      return "";
    }
    if (typeof response.text === "function") {
      const text = await response.text();
      if (!text) return "";
      const data = JSON.parse(text);
      if (data && typeof data.error === "string") return data.error.trim();
    }
  } catch {
    // A body without a JSON sentence adds no detail to the failure.
  }
  return "";
}

function resolveTimer(deps, key) {
  if (hasOwn(deps, key)) return deps[key];
  const raw = globalThis[key];
  return typeof raw === "function" ? raw.bind(globalThis) : null;
}

export function createPlayer(deps = {}) {
  const audio = deps.audio || null;
  const fetchFn =
    deps.fetch ||
    (typeof globalThis.fetch === "function"
      ? globalThis.fetch.bind(globalThis)
      : null);
  const clock = typeof deps.clock === "function" ? deps.clock : () => Date.now();
  const doc = deps.document || null;
  const sessionId = String(deps.sessionId || "");
  const setTimer = resolveTimer(deps, "setTimeout");
  const clearTimer = resolveTimer(deps, "clearTimeout");
  const AbortControllerCtor =
    deps.AbortController ||
    (typeof globalThis.AbortController === "function"
      ? globalThis.AbortController
      : null);
  const createObjectURL =
    deps.createObjectURL ||
    ((blob) => {
      if (typeof URL === "undefined" || typeof URL.createObjectURL !== "function") {
        throw new Error("object URLs are unavailable");
      }
      return URL.createObjectURL(blob);
    });
  const revokeObjectURL =
    deps.revokeObjectURL ||
    ((url) => {
      if (typeof URL !== "undefined" && typeof URL.revokeObjectURL === "function") {
        URL.revokeObjectURL(url);
      }
    });

  const listeners = new Set();
  const docListeners = [];
  const failures = new Map();
  const failureNodes = new Map();
  const pendingStoreOps = new Map();
  const injectedStore = hasOwn(deps, "audioStore");
  let audioStore = injectedStore ? deps.audioStore || null : null;
  let storeResolved = injectedStore;
  let active = null;
  let generation = 0;
  let recording = false;
  let message = "";
  let focusedEventId = null;
  let unlocked = false;
  let unlocking = null;

  function resolveStore() {
    if (storeResolved) return audioStore;
    storeResolved = true;
    const userKey = hasOwn(deps, "userKey")
      ? String(deps.userKey || "")
      : readDocumentUserKey(doc);
    if (!userKey) return null;
    try {
      const open =
        typeof deps.openAudioStore === "function" ? deps.openAudioStore : openAudioStore;
      const options = { userKey, now: clock };
      if (hasOwn(deps, "indexedDB")) options.indexedDB = deps.indexedDB;
      audioStore = open(options);
    } catch {
      audioStore = null;
    }
    return audioStore;
  }

  // trackStoreOp serializes writes and removals per key and never rejects, so
  // a failed or full store cannot interrupt playback.
  function trackStoreOp(kind, key, start) {
    const id = storeOpID(kind, key);
    const previous = pendingStoreOps.get(id);
    const run = () => {
      try {
        return Promise.resolve(start());
      } catch {
        return Promise.resolve();
      }
    };
    const op = (previous ? previous.then(run) : run()).catch(() => {});
    pendingStoreOps.set(id, op);
    op.then(() => {
      if (pendingStoreOps.get(id) === op) pendingStoreOps.delete(id);
    });
    return op;
  }

  function lookupStoredPart(store, eventId, offset) {
    const key = replyPartKey(eventId, offset);
    const id = storeOpID(REPLY_STORE_KIND, key);
    const pending = pendingStoreOps.get(id);
    const read = () => {
      try {
        return Promise.resolve(store.get(REPLY_STORE_KIND, key));
      } catch {
        return Promise.resolve(null);
      }
    };
    return (pending ? pending.then(read) : read()).catch(() => null);
  }

  function storedPartFromEntry(entry, eventId, offset) {
    if (!entry || entry.kind !== REPLY_STORE_KIND) return null;
    if (entry.key !== replyPartKey(eventId, offset)) return null;
    if (entry.sessionId !== sessionId) return null;
    const meta = entry.meta;
    if (!meta || typeof meta !== "object") return null;
    const nextOffset = meta.nextOffset;
    if (!Number.isInteger(nextOffset) || nextOffset < 0) return null;
    if (typeof meta.done !== "boolean") return null;
    if (!entry.blob) return null;
    let url;
    try {
      url = createObjectURL(entry.blob);
    } catch {
      return null;
    }
    return {
      offset,
      nextOffset,
      isLast: meta.done,
      url,
      released: false,
    };
  }

  function rememberPart(eventId, offset, blob, mimeType, nextOffset, isLast) {
    const store = resolveStore();
    if (!store || typeof store.put !== "function") return;
    const key = replyPartKey(eventId, offset);
    trackStoreOp(REPLY_STORE_KIND, key, () =>
      store.put({
        kind: REPLY_STORE_KIND,
        key,
        sessionId,
        blob,
        mimeType: mimeType || "",
        meta: { nextOffset, done: !!isLast },
      }),
    );
  }

  function forgetPart(eventId, offset) {
    const store = resolveStore();
    if (!store || typeof store.remove !== "function" || !eventId) return;
    const key = replyPartKey(eventId, offset);
    trackStoreOp(REPLY_STORE_KIND, key, () => store.remove(REPLY_STORE_KIND, key));
  }

  function clearStoredAudio() {
    const store = resolveStore();
    if (!store || typeof store.clearAll !== "function") return;
    const pending = Array.from(new Set(pendingStoreOps.values()));
    Promise.all(pending)
      .then(() => store.clearAll())
      .catch(() => {});
  }

  function emitOutcome(eventId, outcome) {
    for (const listener of listeners) {
      try {
        listener({ eventId, outcome });
      } catch {
        // A broken listener must not break playback.
      }
    }
  }

  function setMessage(text) {
    message = text || "";
    renderStatus();
  }

  function renderStatus() {
    if (!doc || typeof doc.querySelector !== "function") return;
    const el = doc.querySelector("[data-reply-player-message]");
    if (el) el.textContent = message;
  }

  function eventIdOf(button) {
    if (!button || typeof button.getAttribute !== "function") return "";
    return button.getAttribute("data-reply-event-id") || "";
  }

  function closestMatch(node, selector) {
    if (!node || typeof node.closest !== "function") return null;
    return node.closest(selector);
  }

  function closestReplyButton(node) {
    return closestMatch(node, REPLY_PLAY_SELECTOR);
  }

  function createFailureNode(eventId) {
    if (!doc) return null;
    let template = deps.failureTemplate || null;
    if (!template && typeof doc.querySelector === "function") {
      try {
        template = doc.querySelector(FAILURE_TEMPLATE_SELECTOR);
      } catch {
        template = null;
      }
    }
    let node = null;
    if (template && template.content && typeof template.content.querySelector === "function") {
      const root = template.content.querySelector(REPLY_FAILURE_SELECTOR);
      if (root && typeof root.cloneNode === "function") node = root.cloneNode(true);
    }
    if (!node && typeof doc.createElement === "function") {
      node = doc.createElement("span");
      node.setAttribute("data-reply-failure", "");
      node.setAttribute("role", "alert");
      const textEl = doc.createElement("span");
      textEl.setAttribute("data-reply-failure-message", "");
      textEl.textContent = FAILURE_TEXT;
      node.appendChild(textEl);
      const detailEl = doc.createElement("span");
      detailEl.setAttribute("data-reply-failure-detail", "");
      detailEl.hidden = true;
      node.appendChild(detailEl);
      const retryEl = doc.createElement("button");
      retryEl.setAttribute("type", "button");
      retryEl.setAttribute("data-reply-retry", "");
      retryEl.textContent = "Retry";
      node.appendChild(retryEl);
    }
    if (!node) return null;
    if (typeof node.setAttribute === "function") {
      node.setAttribute("data-reply-event-id", eventId);
    }
    return node;
  }

  function updateFailureNode(node, eventId, failure) {
    if (!node) return;
    if (typeof node.setAttribute === "function") {
      node.setAttribute("data-reply-event-id", eventId);
    }
    const detail = failure && failure.detail ? failure.detail : "";
    let detailEl = null;
    let retryEl = null;
    if (typeof node.querySelector === "function") {
      detailEl = node.querySelector("[data-reply-failure-detail]");
      retryEl = node.querySelector(REPLY_RETRY_SELECTOR);
    }
    if (detailEl) {
      detailEl.textContent = detail;
      try {
        detailEl.hidden = detail === "";
      } catch {
        // ignore
      }
    }
    if (retryEl) retryEl.disabled = recording;
  }

  function detachFailureNode(node) {
    if (!node) return;
    const parent = node.parentNode || null;
    if (parent && typeof parent.removeChild === "function") {
      try {
        parent.removeChild(node);
      } catch {
        // ignore
      }
    }
  }

  function placeFailureNode(button, node) {
    if (!button || !node) return;
    const parent = button.parentNode || null;
    if (!parent || typeof parent.insertBefore !== "function") return;
    const next = typeof button.nextSibling !== "undefined" ? button.nextSibling : null;
    if (node.parentNode === parent && next === node) return;
    try {
      parent.insertBefore(node, next);
    } catch {
      // Placement is best-effort.
    }
  }

  function clearFailure(eventId) {
    if (!failures.has(eventId)) return;
    failures.delete(eventId);
    const node = failureNodes.get(eventId);
    if (node) {
      detachFailureNode(node);
      failureNodes.delete(eventId);
    }
  }

  function recordFailure(eventId, detail, offset) {
    if (!eventId) return;
    failures.set(eventId, {
      detail: detail || "",
      offset: typeof offset === "number" && offset >= 0 ? offset : 0,
    });
  }

  function renderFailureNodes() {
    if (!doc || typeof doc.querySelectorAll !== "function") return;
    const buttons = doc.querySelectorAll(REPLY_PLAY_SELECTOR);
    const buttonByEvent = new Map();
    for (let i = 0; i < buttons.length; i++) {
      const id = eventIdOf(buttons[i]);
      if (id && !buttonByEvent.has(id)) buttonByEvent.set(id, buttons[i]);
    }
    for (const [eventId, node] of failureNodes) {
      if (!failures.has(eventId)) {
        detachFailureNode(node);
        failureNodes.delete(eventId);
      } else if (!buttonByEvent.has(eventId)) {
        detachFailureNode(node);
      }
    }
    for (const [eventId, failure] of failures) {
      const button = buttonByEvent.get(eventId);
      if (!button) continue;
      let node = failureNodes.get(eventId);
      if (!node) {
        node = createFailureNode(eventId);
        if (!node) continue;
        failureNodes.set(eventId, node);
      }
      updateFailureNode(node, eventId, failure);
      placeFailureNode(button, node);
    }
  }

  function activeEventId() {
    if (!active || active.aborted) return "";
    return active.eventId;
  }

  function applyButtonState(button, activeId) {
    if (!button) return;
    const eventId = eventIdOf(button);
    const isActive = eventId !== "" && eventId === activeId;
    const label = isActive ? STOP_LABEL : PLAY_LABEL;
    if (typeof button.setAttribute === "function") {
      button.setAttribute("aria-label", label);
      button.setAttribute("title", label);
      button.setAttribute("aria-pressed", isActive ? "true" : "false");
    }
    const labelEl =
      typeof button.querySelector === "function"
        ? button.querySelector("[data-reply-label]")
        : null;
    if (labelEl) labelEl.textContent = isActive ? STOP_TEXT : PLAY_TEXT;
    button.disabled = recording;
  }

  // sync puts module state back onto any freshly rendered play controls.
  function sync() {
    renderStatus();
    if (!doc || typeof doc.querySelectorAll !== "function") return;
    const activeId = activeEventId();
    const buttons = doc.querySelectorAll(REPLY_PLAY_SELECTOR);
    let focusTarget = null;
    for (let i = 0; i < buttons.length; i++) {
      const button = buttons[i];
      applyButtonState(button, activeId);
      if (focusedEventId && eventIdOf(button) === focusedEventId) {
        focusTarget = button;
      }
    }
    renderFailureNodes();
    if (
      focusTarget &&
      typeof focusTarget.focus === "function" &&
      doc.activeElement !== focusTarget
    ) {
      try {
        focusTarget.focus();
      } catch {
        // Focus restoration is best-effort.
      }
    }
  }

  function releasePart(part) {
    if (!part || part.released) return;
    part.released = true;
    try {
      revokeObjectURL(part.url);
    } catch {
      // Releasing a URL is best-effort.
    }
  }

  function resetAudio() {
    if (!audio) return;
    try {
      audio.pause();
    } catch {
      // ignore
    }
    try {
      if (typeof audio.removeAttribute === "function") audio.removeAttribute("src");
      else audio.src = "";
    } catch {
      // ignore
    }
    try {
      if (typeof audio.load === "function") audio.load();
    } catch {
      // ignore
    }
  }

  function abortInFlight(token) {
    if (!token.inFlight) return;
    const inFlight = token.inFlight;
    token.inFlight = null;
    if (inFlight.controller && typeof inFlight.controller.abort === "function") {
      try {
        inFlight.controller.abort();
      } catch {
        // ignore
      }
    }
  }

  function clearPartTimer(token) {
    if (!token) return;
    if (token.partTimer != null && typeof clearTimer === "function") {
      try {
        clearTimer(token.partTimer);
      } catch {
        // ignore
      }
    }
    token.partTimer = null;
  }

  function armPartTimer(token, offset) {
    if (!token) return;
    clearPartTimer(token);
    token.neededOffset = offset;
    if (typeof setTimer !== "function") return;
    try {
      const timer = setTimer(() => {
        token.partTimer = null;
        if (active !== token || token.aborted) return;
        if (token.neededOffset !== offset) return;
        abortInFlight(token);
        failActive(token, FAILED_MESSAGE, "");
      }, REPLY_PART_TIMEOUT_MS);
      // Node's timer handle exposes unref; browser timers do not.
      if (timer && typeof timer.unref === "function") timer.unref();
      token.partTimer = timer;
    } catch {
      token.partTimer = null;
    }
  }

  function markSoundStarted(token, part) {
    if (active !== token || token.aborted) return;
    const offset =
      part && typeof part.offset === "number" ? part.offset : token.neededOffset;
    if (token.neededOffset !== null && offset !== token.neededOffset) return;
    clearPartTimer(token);
    token.neededOffset = null;
    if (failures.has(token.eventId)) {
      clearFailure(token.eventId);
      sync();
    }
  }

  function clearToken(token) {
    token.aborted = true;
    clearPartTimer(token);
    token.neededOffset = null;
    abortInFlight(token);
    releasePart(token.currentPart);
    releasePart(token.bufferedPart);
    token.currentPart = null;
    token.bufferedPart = null;
  }

  function blockActive(token) {
    if (active !== token || token.aborted) return;
    unlocked = false;
    const eventId = token.eventId;
    clearToken(token);
    active = null;
    message = "";
    resetAudio();
    sync();
    emitOutcome(eventId, PLAYBACK_OUTCOMES.BLOCKED);
  }

  // unlock starts a silent clip on the page's audio element; a browser that
  // only grants sound per element (Safari) accepts later parts once this play
  // call happens inside a user gesture.
  function unlock() {
    if (unlocking) return unlocking;
    if (!audio || unlocked) return Promise.resolve(true);
    let played;
    try {
      audio.src = AUDIO_UNLOCK_DATA_URL;
      if (typeof audio.load === "function") audio.load();
      played = typeof audio.play === "function" ? audio.play() : undefined;
    } catch (error) {
      if (isNotAllowedError(error)) return Promise.resolve(false);
      unlocked = true;
      return Promise.resolve(true);
    }
    if (played && typeof played.then === "function") {
      unlocking = Promise.resolve(played).then(
        () => {
          unlocking = null;
          unlocked = true;
          return true;
        },
        (error) => {
          unlocking = null;
          if (isNotAllowedError(error)) return false;
          unlocked = true;
          return true;
        },
      );
      return unlocking;
    }
    unlocked = true;
    return Promise.resolve(true);
  }

  function finishActive(outcome) {
    const token = active;
    if (!token) return;
    const eventId = token.eventId;
    clearToken(token);
    active = null;
    resetAudio();
    sync();
    emitOutcome(eventId, outcome);
  }

  function failActive(token, text, detail) {
    if (active !== token || token.aborted) return;
    const eventId = token.eventId;
    const resumeOffset = token.resumeOffset;
    forgetPart(eventId, resumeOffset);
    clearToken(token);
    active = null;
    message = text || FAILED_MESSAGE;
    resetAudio();
    recordFailure(eventId, detail || "", resumeOffset);
    sync();
    emitOutcome(eventId, PLAYBACK_OUTCOMES.FAILED);
  }

  function isCurrentRequest(token, inFlight) {
    return active === token && !token.aborted && token.inFlight === inFlight;
  }

  function startPart(token, part) {
    if (active !== token || token.aborted) {
      releasePart(part);
      return;
    }
    token.state = PLAYER_STATES.PLAYING;
    token.currentPart = part;
    token.finishedAll = !!part.isLast;
    message = "";
    sync();
    if (audio) {
      try {
        audio.src = part.url;
        if (typeof audio.load === "function") audio.load();
      } catch {
        // A browser media error is handled by the error event.
      }
      let played;
      try {
        played = typeof audio.play === "function" ? audio.play() : undefined;
      } catch {
        failActive(token, FAILED_MESSAGE, "");
        return;
      }
      if (played && typeof played.then === "function") {
        played.then(
          () => markSoundStarted(token, part),
          (error) => {
            if (active === token && !token.aborted) {
              if (isNotAllowedError(error)) blockActive(token);
              else failActive(token, FAILED_MESSAGE, "");
            }
          },
        );
      } else {
        markSoundStarted(token, part);
      }
    } else {
      markSoundStarted(token, part);
    }
    if (!part.isLast) {
      requestPart(token, part.nextOffset);
    }
  }

  function deliverPart(token, part) {
    if (active !== token || token.aborted) {
      releasePart(part);
      return;
    }
    if (token.currentPart) {
      if (token.bufferedPart) releasePart(token.bufferedPart);
      token.bufferedPart = part;
    } else {
      startPart(token, part);
    }
  }

  function startFetch(token, inFlight) {
    if (!isCurrentRequest(token, inFlight)) return;
    const offset = inFlight.offset;
    if (!fetchFn) {
      token.inFlight = null;
      failActive(token, FAILED_MESSAGE, "");
      return;
    }
    let controller = null;
    if (typeof AbortControllerCtor === "function") {
      try {
        controller = new AbortControllerCtor();
      } catch {
        controller = null;
      }
    }
    inFlight.controller = controller;
    const requestUrl = replySpeechUrl(sessionId, token.eventId);
    let pending;
    try {
      pending = fetchFn(requestUrl, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ offset }),
        signal: controller ? controller.signal : undefined,
        credentials: "same-origin",
      });
    } catch {
      token.inFlight = null;
      failActive(token, FAILED_MESSAGE, "");
      return;
    }
    Promise.resolve(pending)
      .then(async (response) => {
        if (!isCurrentRequest(token, inFlight)) return;
        if (isSignInRedirect(response)) {
          failActive(token, SIGNIN_MESSAGE, SIGNIN_MESSAGE);
          return;
        }
        if (!response || !response.ok) {
          const detail = await readErrorDetail(response);
          if (!isCurrentRequest(token, inFlight)) return;
          failActive(token, FAILED_MESSAGE, detail);
          return;
        }
        const nextOffset = parseNextOffset(response);
        if (nextOffset === null) {
          failActive(token, FAILED_MESSAGE, "");
          return;
        }
        const isLast = parseDone(response);
        const contentType = headerValue(response, "content-type");
        let blob;
        try {
          blob = await response.blob();
        } catch {
          if (isCurrentRequest(token, inFlight)) {
            failActive(token, FAILED_MESSAGE, "");
          }
          return;
        }
        if (!isCurrentRequest(token, inFlight)) return;
        token.inFlight = null;
        const mimeType =
          blob && typeof blob.type === "string" && blob.type ? blob.type : contentType;
        rememberPart(token.eventId, offset, blob, mimeType, nextOffset, isLast);
        let objectUrl;
        try {
          objectUrl = createObjectURL(blob);
        } catch {
          failActive(token, FAILED_MESSAGE, "");
          return;
        }
        const part = {
          offset,
          nextOffset,
          isLast,
          url: objectUrl,
          released: false,
        };
        deliverPart(token, part);
      })
      .catch(() => {
        if (!isCurrentRequest(token, inFlight)) return;
        token.inFlight = null;
        failActive(token, FAILED_MESSAGE, "");
      });
  }

  function requestPart(token, offset) {
    if (active !== token || token.aborted) return;
    if (token.inFlight) return;
    const inFlight = { controller: null, offset };
    token.inFlight = inFlight;
    const store = resolveStore();
    if (!store || typeof store.get !== "function") {
      startFetch(token, inFlight);
      return;
    }
    lookupStoredPart(store, token.eventId, offset).then((entry) => {
      if (!isCurrentRequest(token, inFlight)) return;
      const stored = storedPartFromEntry(entry, token.eventId, offset);
      if (stored) {
        token.inFlight = null;
        deliverPart(token, stored);
        return;
      }
      startFetch(token, inFlight);
    });
  }

  function handleAudioEnded() {
    const token = active;
    if (!token || token.aborted) return;
    const finishedPart = token.currentPart;
    token.currentPart = null;
    clearPartTimer(token);
    resetAudio();
    if (finishedPart) {
      token.resumeOffset = finishedPart.nextOffset;
      releasePart(finishedPart);
    }
    if (token.bufferedPart) {
      const next = token.bufferedPart;
      token.bufferedPart = null;
      if (finishedPart) armPartTimer(token, next.offset);
      startPart(token, next);
      return;
    }
    if (token.finishedAll) {
      finishActive(PLAYBACK_OUTCOMES.FINISHED);
      return;
    }
    token.state = PLAYER_STATES.LOADING;
    if (finishedPart) armPartTimer(token, finishedPart.nextOffset);
    sync();
  }

  function handleAudioPlaying() {
    const token = active;
    if (!token || token.aborted) return;
    markSoundStarted(token, token.currentPart);
  }

  function handleAudioError() {
    const token = active;
    if (!token || token.aborted || !token.currentPart) return;
    failActive(token, FAILED_MESSAGE, "");
  }

  function startReply(eventId, startOffset) {
    const token = {
      id: ++generation,
      eventId,
      state: PLAYER_STATES.LOADING,
      aborted: false,
      currentPart: null,
      bufferedPart: null,
      inFlight: null,
      finishedAll: false,
      resumeOffset: startOffset,
      neededOffset: null,
      partTimer: null,
    };
    active = token;
    message = "";
    sync();
    armPartTimer(token, startOffset);
    requestPart(token, startOffset);
  }

  function playReply(eventId) {
    if (!eventId || recording) return;
    if (active) finishActive(PLAYBACK_OUTCOMES.STOPPED);
    startReply(eventId, 0);
  }

  function retryReply(eventId, offset) {
    if (!eventId || recording) return;
    if (active) finishActive(PLAYBACK_OUTCOMES.STOPPED);
    const startOffset =
      typeof offset === "number" && Number.isInteger(offset) && offset >= 0
        ? offset
        : 0;
    startReply(eventId, startOffset);
  }

  function stop() {
    if (!active) return;
    finishActive(PLAYBACK_OUTCOMES.STOPPED);
  }

  function handleClick(event) {
    const target = event && event.target;
    const retryButton = closestMatch(target, REPLY_RETRY_SELECTOR);
    if (retryButton) {
      if (typeof event.preventDefault === "function") event.preventDefault();
      const failureRoot = closestMatch(retryButton, REPLY_FAILURE_SELECTOR);
      const failedId = failureRoot ? eventIdOf(failureRoot) : "";
      const failure = failedId ? failures.get(failedId) : null;
      if (!failure || recording) return;
      unlock();
      retryReply(failedId, failure.offset);
      return;
    }
    const button = closestReplyButton(target);
    if (!button) return;
    if (typeof event.preventDefault === "function") event.preventDefault();
    if (recording) return;
    const eventId = eventIdOf(button);
    if (!eventId) return;
    if (active && active.eventId === eventId) {
      stop();
    } else {
      unlock();
      playReply(eventId);
    }
  }

  function handleFocusIn(event) {
    const button = closestReplyButton(event && event.target);
    if (!button) return;
    const eventId = eventIdOf(button);
    if (eventId) focusedEventId = eventId;
  }

  function handleFocusOut(event) {
    const button = closestReplyButton(event && event.target);
    if (!button) return;
    // relatedTarget is null when a swap removes the focused control; keep
    // the id so sync can put focus on its replacement.
    if (!event || event.relatedTarget == null) return;
    const nextButton = closestReplyButton(event.relatedTarget);
    focusedEventId = nextButton ? eventIdOf(nextButton) : null;
  }

  function handleRecordingStart() {
    recording = true;
    if (active) finishActive(PLAYBACK_OUTCOMES.STOPPED);
    sync();
  }

  function handleRecordingEnd() {
    recording = false;
    sync();
  }

  function handleAudioClear() {
    if (active) finishActive(PLAYBACK_OUTCOMES.STOPPED);
    clearStoredAudio();
  }

  function listenDoc(name, handler) {
    if (!doc || typeof doc.addEventListener !== "function") return;
    try {
      doc.addEventListener(name, handler);
      docListeners.push([name, handler]);
    } catch {
      // Event wiring is best-effort.
    }
  }

  if (audio && typeof audio.addEventListener === "function") {
    audio.addEventListener("ended", handleAudioEnded);
    audio.addEventListener("error", handleAudioError);
    audio.addEventListener("playing", handleAudioPlaying);
  }
  listenDoc("click", handleClick);
  listenDoc("focusin", handleFocusIn);
  listenDoc("focusout", handleFocusOut);
  listenDoc(RECORDING_START_EVENT, handleRecordingStart);
  listenDoc(RECORDING_END_EVENT, handleRecordingEnd);
  listenDoc(AUDIO_CLEAR_EVENT, handleAudioClear);
  listenDoc("htmx:after:swap", sync);
  listenDoc("htmx:afterSwap", sync);

  sync();

  return {
    playReply,
    stop,
    sync,
    unlock,
    getState() {
      return active ? active.state : PLAYER_STATES.IDLE;
    },
    getActiveEventId() {
      return activeEventId();
    },
    getMessage() {
      return message;
    },
    getReplyFailure(eventId) {
      const failure = failures.get(eventId);
      if (!failure) return null;
      return { detail: failure.detail, offset: failure.offset };
    },
    isRecording() {
      return recording;
    },
    onOutcome(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    dispose() {
      if (active) {
        const token = active;
        clearToken(token);
        active = null;
      }
      resetAudio();
      for (const [name, handler] of docListeners) {
        try {
          doc.removeEventListener(name, handler);
        } catch {
          // ignore
        }
      }
      docListeners.length = 0;
      if (audio && typeof audio.removeEventListener === "function") {
        try {
          audio.removeEventListener("ended", handleAudioEnded);
          audio.removeEventListener("error", handleAudioError);
          audio.removeEventListener("playing", handleAudioPlaying);
        } catch {
          // ignore
        }
      }
      listeners.clear();
    },
  };
}
