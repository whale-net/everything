// Automatic reading of new replies on the session page. The player,
// document and preference storage are supplied by the caller so Node tests
// can drive the queue without a DOM.

import { getPref, setPref } from "./voice_prefs.js";
import {
  RECORDING_END_EVENT,
  RECORDING_START_EVENT,
  REPLY_PLAY_SELECTOR,
} from "./player.js";

export const READ_ALOUD_PREF = "read-aloud";
export const READ_ALOUD_TOGGLE_SELECTOR = "[data-reply-read-aloud]";

function hasOwn(object, key) {
  return Object.prototype.hasOwnProperty.call(object, key);
}

function eventIdOf(node) {
  if (!node || typeof node.getAttribute !== "function") return "";
  const attr = node.getAttribute("data-reply-event-id");
  if (typeof attr === "string" && attr) return attr;
  const dataset = node.dataset;
  if (dataset && typeof dataset.replyEventId === "string") {
    return dataset.replyEventId;
  }
  return "";
}

function replyIdsInPageOrder(doc) {
  const ids = [];
  if (!doc || typeof doc.querySelectorAll !== "function") return ids;
  let nodes;
  try {
    nodes = doc.querySelectorAll(REPLY_PLAY_SELECTOR);
  } catch {
    return ids;
  }
  if (!nodes) return ids;
  for (let i = 0; i < nodes.length; i++) {
    const id = eventIdOf(nodes[i]);
    if (id) ids.push(id);
  }
  return ids;
}

function closestMatch(node, selector) {
  if (!node || typeof node.closest !== "function") return null;
  try {
    return node.closest(selector);
  } catch {
    return null;
  }
}

/**
 * Creates the read-aloud queue.
 *
 * Dependencies: player (playReply, stop, getActiveEventId, isRecording,
 * onOutcome), document (transcript reply controls, the toggle and DOM
 * events), and optional getPref/setPref (default voice_prefs.js). The
 * toggle's pref name is "read-aloud".
 */
export function createReadAloud(deps = {}) {
  const doc = hasOwn(deps, "document")
    ? deps.document
    : typeof globalThis.document !== "undefined"
      ? globalThis.document
      : null;
  const player = deps.player || null;
  const readPref = typeof deps.getPref === "function" ? deps.getPref : getPref;
  const writePref = typeof deps.setPref === "function" ? deps.setPref : setPref;

  const seen = new Set();
  const queue = [];
  const registrations = [];
  let enabled = false;
  let recording = false;
  let advanceScheduled = false;
  let outcomeSeq = 0;
  let disposed = false;
  let toggle = null;
  let toggleBound = false;
  let unsubscribeOutcome = null;

  function isRecording() {
    if (recording) return true;
    if (player && typeof player.isRecording === "function") {
      try {
        return Boolean(player.isRecording());
      } catch {
        return false;
      }
    }
    return false;
  }

  function activeEventId() {
    if (!player || typeof player.getActiveEventId !== "function") return "";
    try {
      return player.getActiveEventId() || "";
    } catch {
      return "";
    }
  }

  function removeFromQueue(eventId) {
    for (let i = queue.length - 1; i >= 0; i--) {
      if (queue[i] === eventId) queue.splice(i, 1);
    }
  }

  function findToggle() {
    if (deps.toggle) return deps.toggle;
    if (!doc || typeof doc.querySelector !== "function") return null;
    try {
      return doc.querySelector(READ_ALOUD_TOGGLE_SELECTOR);
    } catch {
      return null;
    }
  }

  function syncToggle() {
    if (!toggle) return;
    try {
      toggle.checked = enabled;
    } catch {
      // A read-only toggle still leaves the queue working.
    }
  }

  function markPresentSeen() {
    for (const id of replyIdsInPageOrder(doc)) seen.add(id);
  }

  function listen(node, type, handler) {
    if (!node || typeof node.addEventListener !== "function") return;
    try {
      node.addEventListener(type, handler);
      registrations.push([node, type, handler]);
    } catch {
      // Event wiring is best-effort.
    }
  }

  function scheduleAdvance() {
    if (disposed || advanceScheduled) return;
    if (typeof Promise !== "function") {
      pump();
      return;
    }
    advanceScheduled = true;
    Promise.resolve().then(() => {
      advanceScheduled = false;
      pump();
    });
  }

  function pump() {
    if (disposed || !enabled || isRecording() || activeEventId()) return;
    if (queue.length === 0) return;
    if (!player || typeof player.playReply !== "function") return;
    const eventId = queue.shift();
    const before = outcomeSeq;
    try {
      player.playReply(eventId);
    } catch {
      queue.unshift(eventId);
      return;
    }
    // A refused play (for example a recording started meanwhile) leaves the
    // reply waiting; a synchronous failure advanced through its outcome.
    if (outcomeSeq === before && !activeEventId()) {
      queue.unshift(eventId);
    }
  }

  function scan() {
    if (disposed) return;
    let queued = false;
    for (const id of replyIdsInPageOrder(doc)) {
      if (seen.has(id)) continue;
      seen.add(id);
      if (enabled) {
        queue.push(id);
        queued = true;
      }
    }
    if (queued) pump();
  }

  function handleOutcome(outcome) {
    if (disposed) return;
    const eventId = outcome && typeof outcome.eventId === "string" ? outcome.eventId : "";
    outcomeSeq += 1;
    if (eventId) removeFromQueue(eventId);
    scheduleAdvance();
  }

  function handleClick(event) {
    if (disposed) return;
    const button = closestMatch(event && event.target, REPLY_PLAY_SELECTOR);
    if (!button || button.disabled) return;
    if (isRecording()) return;
    const id = eventIdOf(button);
    if (id) removeFromQueue(id);
  }

  function handleRecordingStart() {
    recording = true;
  }

  function handleRecordingEnd() {
    recording = false;
    scheduleAdvance();
  }

  function applyEnabled(next, persist) {
    const value = Boolean(next);
    const changed = value !== enabled;
    enabled = value;
    if (persist) {
      try {
        writePref(READ_ALOUD_PREF, enabled);
      } catch {
        // A blocked store still keeps the choice for this page.
      }
    }
    syncToggle();
    if (!enabled) {
      queue.length = 0;
      if (player && typeof player.stop === "function") {
        try {
          player.stop();
        } catch {
          // ignore
        }
      }
      return;
    }
    if (changed) {
      // Replies already on the page, or present when the toggle is turned
      // on, are not read.
      markPresentSeen();
    }
  }

  function handleToggleChange() {
    if (!toggle) return;
    applyEnabled(toggle.checked, true);
  }

  enabled = Boolean(readPref(READ_ALOUD_PREF));
  toggle = findToggle();
  syncToggle();
  if (toggle && typeof toggle.addEventListener === "function") {
    toggle.addEventListener("change", handleToggleChange);
    toggleBound = true;
  }
  markPresentSeen();
  if (player && typeof player.onOutcome === "function") {
    try {
      unsubscribeOutcome = player.onOutcome(handleOutcome);
    } catch {
      unsubscribeOutcome = null;
    }
  }
  listen(doc, "htmx:after:swap", scan);
  listen(doc, "htmx:afterSwap", scan);
  listen(doc, "click", handleClick);
  listen(doc, RECORDING_START_EVENT, handleRecordingStart);
  listen(doc, RECORDING_END_EVENT, handleRecordingEnd);

  return {
    isEnabled() {
      return enabled;
    },
    setEnabled(value) {
      applyEnabled(value, true);
    },
    scan,
    getQueue() {
      return [...queue];
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      queue.length = 0;
      advanceScheduled = false;
      if (toggle && toggleBound) {
        try {
          toggle.removeEventListener("change", handleToggleChange);
        } catch {
          // ignore
        }
        toggleBound = false;
      }
      for (const [node, type, handler] of registrations) {
        try {
          node.removeEventListener(type, handler);
        } catch {
          // ignore
        }
      }
      registrations.length = 0;
      if (typeof unsubscribeOutcome === "function") {
        try {
          unsubscribeOutcome();
        } catch {
          // ignore
        }
        unsubscribeOutcome = null;
      }
    },
  };
}
