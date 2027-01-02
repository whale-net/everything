// Browser speech recording state machine for the session composer.
// All browser APIs, the clock and fetch are injected so Node tests can
// drive every state without a DOM or microphone.

import { AUDIO_TTL_MS } from "./audio_store.js";
import { AUTO_STOP_SAMPLE_MS, createSilenceDetector } from "./auto_stop.js";
import { getPref } from "./voice_prefs.js";

export const RECORDER_STATES = Object.freeze({
  IDLE: "idle",
  ASKING: "asking",
  RECORDING: "recording",
  TRANSCRIBING: "transcribing",
  MESSAGE_SHOWN: "message-shown",
});

export const RECORDING_MAX_MS = 5 * 60 * 1000;
export const TRANSCRIPTION_TIMEOUT_MS = 60 * 1000;
export const AUDIO_BITS_PER_SECOND = 24000;
export const MIME_PREFERENCES = Object.freeze([
  "audio/webm;codecs=opus",
  "audio/webm",
  "audio/mp4",
]);
export const RECORDING_START_EVENT = "voice:recording-start";
export const RECORDING_END_EVENT = "voice:recording-end";

const PERMISSION_DENIED_MESSAGE =
  "Microphone access is blocked. Allow it in your browser's site settings, then press the microphone to try again.";
const NO_MICROPHONE_MESSAGE =
  "No microphone was found. Connect a microphone, then try again.";
const UNSUPPORTED_MESSAGE =
  "This browser cannot record audio here. Use a supported browser over HTTPS.";
const MICROPHONE_UNAVAILABLE_MESSAGE =
  "The microphone could not be opened. Check that it is connected and not in use, then try again.";
const RECORDING_FAILED_MESSAGE = "Recording failed. Try again.";
const FAILED_MESSAGE = "Transcription failed. Nothing was added.";
const TIMEOUT_MESSAGE =
  "Transcription failed: no answer within 60 seconds. Nothing was added.";
const NO_SPEECH_MESSAGE = "No speech was heard. Nothing was added.";
const SIGNIN_MESSAGE =
  "You were redirected to sign in. Sign in again, then try again.";
const LIMIT_MESSAGE = "Recording stopped at the 5-minute limit.";
const AUTO_STOP_MESSAGE = "Recording stopped because you stopped speaking.";
const ADDED_MESSAGE = "Transcription added.";
const KEPT_WAITING_MESSAGE = "A saved recording is waiting to be transcribed.";
const KEPT_FIRST_MESSAGE =
  "A saved recording is waiting. Retry or discard it before recording again.";
const RECORDING_KIND = "recording";
const AUDIO_CLEAR_EVENT = "voice:audio-clear";

function hasOwn(object, key) {
  return Object.prototype.hasOwnProperty.call(object, key);
}

function resolveDep(deps, key, globalName) {
  if (hasOwn(deps, key)) return deps[key];
  const raw = globalThis[globalName];
  return typeof raw === "undefined" ? undefined : raw;
}

function joinMessages(first, second) {
  if (!first) return second || "";
  if (!second) return first;
  return `${first} ${second}`;
}

function isSignInRedirect(response) {
  if (!response) return false;
  const headers = response.headers;
  let contentType = "";
  if (headers && typeof headers.get === "function") {
    contentType = headers.get("content-type") || "";
  } else if (headers && typeof headers === "object") {
    contentType = headers["content-type"] || headers["Content-Type"] || "";
  }
  if (/text\/html/i.test(String(contentType))) return true;
  const url = String(response.url || "");
  if (!url) return false;
  return /(^|\/)(auth\/)?(login|signin|sign-in)(\/|\?|$)/i.test(url);
}

function responseIsOk(response) {
  if (!response) return false;
  if (typeof response.ok === "boolean") return response.ok;
  if (typeof response.status === "number") {
    return response.status >= 200 && response.status < 300;
  }
  return true;
}

async function readResponseJSON(response) {
  if (!response) return null;
  if (typeof response.json === "function") return await response.json();
  if (typeof response.text === "function") return JSON.parse(await response.text());
  return null;
}

function preferredMimeType(MediaRecorderCtor) {
  if (!MediaRecorderCtor) return "";
  if (typeof MediaRecorderCtor.isTypeSupported !== "function") {
    return MIME_PREFERENCES[0];
  }
  for (const mimeType of MIME_PREFERENCES) {
    try {
      if (MediaRecorderCtor.isTypeSupported(mimeType)) return mimeType;
    } catch {
      // Treat a throwing feature check as unsupported for that format.
    }
  }
  return "";
}

function stopStreamTracks(stream) {
  if (!stream) return;
  let tracks = [];
  if (typeof stream.getTracks === "function") {
    tracks = stream.getTracks() || [];
  } else if (Array.isArray(stream.tracks)) {
    tracks = stream.tracks;
  }
  for (const track of tracks) {
    try {
      if (track && typeof track.stop === "function") track.stop();
    } catch {
      // Releasing a microphone track is best-effort.
    }
  }
}

/**
 * Creates the recorder state machine.
 *
 * Dependencies are injected: sessionId, MediaRecorder, navigator (for
 * getUserMedia/mediaDevices), document (for dispatching DOM events),
 * fetch, now, setTimeout, clearTimeout. Optional getTextarea resolves the
 * current composer textarea (looked up on every insertion so a composer
 * swap keeps working); onChange receives state updates. Optional
 * levelSource(stream) returns { sample(), close() } for auto-stop and is
 * closed on every recording end path.
 */
export function createRecorder(deps = {}) {
  const doc = resolveDep(deps, "document", "document");
  const nav = resolveDep(deps, "navigator", "navigator");
  const MediaRecorderCtor = resolveDep(deps, "MediaRecorder", "MediaRecorder");
  const fetchFn = resolveDep(deps, "fetch", "fetch");
  const AbortControllerCtor = resolveDep(deps, "AbortController", "AbortController");
  const BlobCtor = resolveDep(deps, "Blob", "Blob");
  const CustomEventCtor = resolveDep(deps, "CustomEvent", "CustomEvent");
  const EventCtor = resolveDep(deps, "Event", "Event");
  const setTimer = resolveDep(deps, "setTimeout", "setTimeout");
  const clearTimer = resolveDep(deps, "clearTimeout", "clearTimeout");
  const nowMs = typeof deps.now === "function" ? deps.now : () => Date.now();
  const audioStore = deps.audioStore || null;
  let audioStoreUsable = Boolean(audioStore);
  const readPref = typeof deps.getPref === "function" ? deps.getPref : getPref;
  const levelSourceFactory =
    typeof deps.levelSource === "function" ? deps.levelSource : null;

  let state = {
    status: RECORDER_STATES.IDLE,
    sessionId: deps.sessionId || "",
    error: "",
    message: "",
    elapsedMs: 0,
    limitReached: false,
    canRetry: false,
  };

  const listeners = [];
  if (typeof deps.onChange === "function") listeners.push(deps.onChange);
  let settleWaiters = [];

  let stream = null;
  let mediaRecorder = null;
  let chunks = [];
  let tickTimer = null;
  let limitTimer = null;
  let levelTimer = null;
  let levelHandle = null;
  let silenceDetector = null;
  let lastLevelRunning = null;
  let lastLevelDiagnostics = null;
  let activeTake = null;
  let activeUpload = null;
  let keptRecording = null;
  let keptExpiryTimer = null;
  let disposed = false;
  let initialLoad = null;

  function getState() {
    return { ...state };
  }

  function notifyListeners() {
    const snapshot = getState();
    for (const listener of listeners) {
      try {
        listener(snapshot);
      } catch {
        // A broken listener must not break the recorder.
      }
    }
  }

  function settleWaitersNow() {
    const waiters = settleWaiters;
    settleWaiters = [];
    const snapshot = getState();
    for (const resolve of waiters) resolve(snapshot);
  }

  function setStatus(status, patch = {}) {
    state = { ...state, ...patch, status };
    notifyListeners();
    if (status === RECORDER_STATES.IDLE || status === RECORDER_STATES.MESSAGE_SHOWN) {
      settleWaitersNow();
    }
  }

  function patchState(patch) {
    state = { ...state, ...patch };
    notifyListeners();
  }

  function waitForSettle() {
    if (
      state.status === RECORDER_STATES.IDLE ||
      state.status === RECORDER_STATES.MESSAGE_SHOWN
    ) {
      return Promise.resolve(getState());
    }
    return new Promise((resolve) => settleWaiters.push(resolve));
  }

  function dispatchDomEvent(name) {
    let event;
    try {
      if (typeof CustomEventCtor === "function") {
        event = new CustomEventCtor(name, { detail: { sessionId: state.sessionId } });
      } else if (typeof EventCtor === "function") {
        event = new EventCtor(name);
      } else {
        event = { type: name, detail: { sessionId: state.sessionId } };
      }
    } catch {
      event = { type: name, detail: { sessionId: state.sessionId } };
    }
    try {
      if (typeof deps.dispatchEvent === "function") {
        deps.dispatchEvent(event);
      } else if (doc && typeof doc.dispatchEvent === "function") {
        doc.dispatchEvent(event);
      }
    } catch {
      // DOM event delivery is best-effort.
    }
  }

  function dispatchRecordingEnd(take) {
    if (!take || !take.started || take.endDispatched) return;
    take.endDispatched = true;
    dispatchDomEvent(RECORDING_END_EVENT);
  }

  function clearTimers() {
    if (tickTimer != null && typeof clearTimer === "function") {
      try {
        clearTimer(tickTimer);
      } catch {
        // ignore
      }
    }
    tickTimer = null;
    if (limitTimer != null && typeof clearTimer === "function") {
      try {
        clearTimer(limitTimer);
      } catch {
        // ignore
      }
    }
    limitTimer = null;
    if (levelTimer != null && typeof clearTimer === "function") {
      try {
        clearTimer(levelTimer);
      } catch {
        // ignore
      }
    }
    levelTimer = null;
  }

  function closeLevelSource() {
    const handle = levelHandle;
    const detector = silenceDetector;
    if (handle && typeof handle.isRunning === "function") {
      try {
        lastLevelRunning = Boolean(handle.isRunning());
      } catch {
        lastLevelRunning = false;
      }
    }
    if (detector && typeof detector.getDiagnostics === "function") {
      try {
        lastLevelDiagnostics = detector.getDiagnostics();
      } catch {
        // ignore
      }
    }
    levelHandle = null;
    silenceDetector = null;
    if (handle && typeof handle.close === "function") {
      try {
        handle.close();
      } catch {
        // Releasing the analyser is best-effort.
      }
    }
  }

  function scheduleTimer(fn, ms) {
    if (typeof setTimer !== "function") return null;
    try {
      return setTimer(fn, ms);
    } catch {
      return null;
    }
  }

  function clearKeptExpiryTimer() {
    if (keptExpiryTimer != null && typeof clearTimer === "function") {
      try {
        clearTimer(keptExpiryTimer);
      } catch {
        // ignore
      }
    }
    keptExpiryTimer = null;
  }

  function removeKeptFromStore() {
    if (!audioStoreUsable || !audioStore || !state.sessionId) {
      return Promise.resolve();
    }
    if (typeof audioStore.remove !== "function") return Promise.resolve();
    try {
      return Promise.resolve(audioStore.remove(RECORDING_KIND, state.sessionId)).catch(
        () => {},
      );
    } catch {
      return Promise.resolve();
    }
  }

  function scheduleKeptExpiry(record) {
    clearKeptExpiryTimer();
    if (!record || typeof record.createdAt !== "number") return;
    const remaining = record.createdAt + AUDIO_TTL_MS - nowMs();
    keptExpiryTimer = scheduleTimer(() => expireKept(), Math.max(0, remaining));
  }

  function expireKept() {
    keptExpiryTimer = null;
    const hadKept = keptRecording != null || state.canRetry;
    keptRecording = null;
    if (!hadKept) return;
    removeKeptFromStore();
    if (
      state.status === RECORDER_STATES.ASKING ||
      state.status === RECORDER_STATES.RECORDING ||
      state.status === RECORDER_STATES.TRANSCRIBING
    ) {
      patchState({ canRetry: false });
      return;
    }
    setStatus(RECORDER_STATES.IDLE, {
      error: "",
      message: "",
      elapsedMs: 0,
      limitReached: false,
      canRetry: false,
    });
  }

  function handleAudioClear() {
    const hadKept = keptRecording != null || state.canRetry;
    keptRecording = null;
    clearKeptExpiryTimer();
    if (hadKept) removeKeptFromStore();
    if (!hadKept) return;
    if (
      state.status === RECORDER_STATES.ASKING ||
      state.status === RECORDER_STATES.RECORDING ||
      state.status === RECORDER_STATES.TRANSCRIBING
    ) {
      patchState({ canRetry: false });
      return;
    }
    setStatus(RECORDER_STATES.IDLE, {
      error: "",
      message: "",
      elapsedMs: 0,
      limitReached: false,
      canRetry: false,
    });
  }

  function loadKeptRecording() {
    if (!audioStoreUsable || !audioStore || !state.sessionId) {
      return Promise.resolve();
    }
    if (typeof audioStore.list !== "function") {
      audioStoreUsable = false;
      return Promise.resolve();
    }
    let listing;
    try {
      listing = audioStore.list(RECORDING_KIND, state.sessionId);
    } catch {
      audioStoreUsable = false;
      return Promise.resolve();
    }
    return Promise.resolve(listing).then(
      (entries) => {
        if (disposed) return;
        if (!Array.isArray(entries) || entries.length === 0) return;
        const entry = entries[entries.length - 1];
        if (!entry || !entry.blob) return;
        keptRecording = {
          blob: entry.blob,
          mimeType: entry.mimeType || (entry.blob && entry.blob.type) || "",
          createdAt:
            typeof entry.createdAt === "number" ? entry.createdAt : nowMs(),
        };
        scheduleKeptExpiry(keptRecording);
        if (state.status === RECORDER_STATES.IDLE) {
          setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
            error: "kept-recording",
            message: KEPT_WAITING_MESSAGE,
            canRetry: true,
          });
        } else {
          patchState({ canRetry: true });
        }
      },
      () => {
        audioStoreUsable = false;
      },
    );
  }

  function removeKeptMemory() {
    keptRecording = null;
    clearKeptExpiryTimer();
  }

  function persistKeptRecording(blob, mimeType) {
    keptRecording = {
      blob,
      mimeType,
      createdAt: nowMs(),
    };
    scheduleKeptExpiry(keptRecording);
  }

  function scheduleRecordingTimers(take) {
    const tick = () => {
      if (activeTake !== take || take.cancelled || take.failed) return;
      const elapsed = Math.max(0, nowMs() - take.startedAt);
      if (elapsed >= RECORDING_MAX_MS) {
        triggerLimit(take);
        return;
      }
      patchState({ elapsedMs: elapsed });
      tickTimer = scheduleTimer(tick, 1000);
    };
    tickTimer = scheduleTimer(tick, 1000);
    limitTimer = scheduleTimer(() => triggerLimit(take), RECORDING_MAX_MS);
  }

  function triggerLimit(take) {
    if (activeTake !== take || take.cancelled || take.failed || take.limitReached) {
      return;
    }
    take.limitReached = true;
    patchState({
      limitReached: true,
      elapsedMs: RECORDING_MAX_MS,
      message: LIMIT_MESSAGE,
    });
    stopRecording(take);
  }

  function triggerAutoStop(take) {
    if (
      activeTake !== take ||
      take.cancelled ||
      take.failed ||
      take.limitReached ||
      take.autoStopped
    ) {
      return;
    }
    take.autoStopped = true;
    patchState({ message: AUTO_STOP_MESSAGE });
    stopRecording(take);
  }

  function scheduleLevelSampling(take) {
    if (!levelHandle || !silenceDetector) return;
    const handle = levelHandle;
    const detector = silenceDetector;
    const sample = () => {
      levelTimer = null;
      if (activeTake !== take || take.autoStopped || take.limitReached) return;
      let running = true;
      if (typeof handle.isRunning === "function") {
        try {
          running = Boolean(handle.isRunning());
        } catch {
          running = false;
        }
      }
      lastLevelRunning = running;
      if (!running) {
        // A suspended AudioContext returns zeros that are not silence; wait
        // for a later gesture to unlock it instead of feeding fake quiet.
        levelTimer = scheduleTimer(sample, AUTO_STOP_SAMPLE_MS);
        return;
      }
      const at = nowMs();
      let level = 0;
      try {
        level = handle.sample();
      } catch {
        level = 0;
      }
      if (activeTake !== take || levelHandle !== handle) return;
      detector.feed(level, at);
      if (typeof detector.getDiagnostics === "function") {
        lastLevelDiagnostics = detector.getDiagnostics();
      }
      if (detector.shouldStop(at)) {
        triggerAutoStop(take);
        return;
      }
      levelTimer = scheduleTimer(sample, AUTO_STOP_SAMPLE_MS);
    };
    levelTimer = scheduleTimer(sample, AUTO_STOP_SAMPLE_MS);
  }

  function stopRecording(take) {
    clearTimers();
    if (!mediaRecorder) {
      handleRecorderStop(take);
      return;
    }
    const recorder = mediaRecorder;
    try {
      if (typeof recorder.state === "string" && recorder.state === "inactive") {
        handleRecorderStop(take);
        return;
      }
      if (typeof recorder.stop === "function") {
        recorder.stop();
        return;
      }
    } catch {
      // Fall through to finalizing with the chunks we already have.
    }
    handleRecorderStop(take);
  }

  function findTextarea() {
    if (typeof deps.getTextarea === "function") return deps.getTextarea();
    if (!doc) return null;
    try {
      if (typeof doc.querySelector === "function") {
        const found = doc.querySelector('#turn-composer textarea[name="input"]');
        if (found) return found;
      }
      if (typeof doc.getElementById === "function") {
        const form = doc.getElementById("turn-composer");
        if (form && typeof form.querySelector === "function") {
          const found = form.querySelector('textarea[name="input"]');
          if (found) return found;
        }
      }
    } catch {
      return null;
    }
    return null;
  }

  function findComposerForm(textarea) {
    if (typeof deps.getComposerForm === "function") return deps.getComposerForm();
    if (textarea && textarea.form) return textarea.form;
    if (!doc) return null;
    try {
      if (typeof doc.getElementById === "function") {
        const form = doc.getElementById("turn-composer");
        if (form) return form;
      }
      if (textarea && typeof textarea.closest === "function") {
        const form = textarea.closest("form");
        if (form) return form;
      }
    } catch {
      return null;
    }
    return null;
  }

  function submitComposer(textarea) {
    const form = findComposerForm(textarea);
    if (!form || typeof form.requestSubmit !== "function") return false;
    try {
      form.requestSubmit();
      return true;
    } catch {
      return false;
    }
  }

  function insertText(textarea, text) {
    const existing = typeof textarea.value === "string" ? textarea.value : "";
    let combined;
    if (existing === "") {
      combined = text;
    } else if (/\s$/.test(existing) || /^\s/.test(text)) {
      combined = existing + text;
    } else {
      combined = `${existing} ${text}`;
    }
    textarea.value = combined;
    try {
      const inputEvent =
        typeof EventCtor === "function"
          ? new EventCtor("input", { bubbles: true })
          : { type: "input", bubbles: true };
      if (typeof textarea.dispatchEvent === "function") {
        textarea.dispatchEvent(inputEvent);
      } else if (typeof deps.dispatchEvent === "function") {
        deps.dispatchEvent(inputEvent);
      }
    } catch {
      // The resize handler is best-effort.
    }
  }

  function makeBlob(recordedChunks, mimeType) {
    if (typeof BlobCtor === "function") {
      try {
        return new BlobCtor(recordedChunks, { type: mimeType });
      } catch {
        // Fall through to a plain chunk list for test doubles.
      }
    }
    return { chunks: recordedChunks, type: mimeType };
  }

  function finishUpload(upload) {
    if (upload.timer != null && typeof clearTimer === "function") {
      try {
        clearTimer(upload.timer);
      } catch {
        // ignore
      }
    }
    upload.timer = null;
    upload.done = true;
    if (activeUpload === upload) activeUpload = null;
  }

  function abortUpload(upload) {
    if (!upload.controller) return;
    try {
      upload.controller.abort();
    } catch {
      // ignore
    }
  }

  function finishUploadError(upload, code, message) {
    finishUpload(upload);
    setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
      error: code,
      message: joinMessages(upload.noticeMessage, message),
      limitReached: upload.limitReached,
      canRetry: keptRecording != null,
    });
  }

  function finishUploadSuccess(upload) {
    finishUpload(upload);
    removeKeptMemory();
    const message = joinMessages(upload.noticeMessage, ADDED_MESSAGE);
    const finalize = () => {
      if (disposed) return;
      setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
        error: "",
        message,
        limitReached: upload.limitReached,
        canRetry: false,
      });
    };
    if (!audioStoreUsable || !audioStore) {
      finalize();
      return;
    }
    Promise.resolve(removeKeptFromStore()).then(finalize, finalize);
  }

  function handleUploadTimeout(upload) {
    if (activeUpload !== upload || upload.done) return;
    upload.done = true;
    activeUpload = null;
    clearTimers();
    if (upload.timer != null && typeof clearTimer === "function") {
      try {
        clearTimer(upload.timer);
      } catch {
        // ignore
      }
    }
    upload.timer = null;
    abortUpload(upload);
    setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
      error: "timeout",
      message: joinMessages(upload.noticeMessage, TIMEOUT_MESSAGE),
      limitReached: upload.limitReached,
      canRetry: keptRecording != null,
    });
  }

  function handleUploadFailure(upload) {
    if (activeUpload !== upload || upload.done) return;
    finishUploadError(upload, "failed", FAILED_MESSAGE);
  }

  async function handleUploadResponse(upload, response) {
    if (activeUpload !== upload || upload.done) return;
    if (isSignInRedirect(response)) {
      finishUploadError(upload, "signin", SIGNIN_MESSAGE);
      return;
    }
    if (!responseIsOk(response)) {
      let serverMessage = "";
      try {
        const data = await readResponseJSON(response);
        if (data && typeof data.error === "string") {
          serverMessage = data.error.trim();
        }
      } catch {
        serverMessage = "";
      }
      if (activeUpload !== upload || upload.done) return;
      const message = serverMessage
        ? `Transcription failed: ${serverMessage}`
        : FAILED_MESSAGE;
      finishUploadError(upload, "failed", message);
      return;
    }
    let data;
    try {
      data = await readResponseJSON(response);
    } catch {
      if (activeUpload !== upload || upload.done) return;
      finishUploadError(upload, "failed", FAILED_MESSAGE);
      return;
    }
    if (activeUpload !== upload || upload.done) return;
    const text = data && typeof data.text === "string" ? data.text : "";
    if (text.trim() === "") {
      finishUploadError(upload, "no-speech", NO_SPEECH_MESSAGE);
      return;
    }
    const textarea = findTextarea();
    if (!textarea) {
      finishUploadError(
        upload,
        "failed",
        "Transcription finished, but the message box is not on the page. Nothing was added.",
      );
      return;
    }
    insertText(textarea, text);
    if (readPref("auto-send")) submitComposer(textarea);
    finishUploadSuccess(upload);
  }

  function takeNotice(take) {
    if (take && take.limitReached) return LIMIT_MESSAGE;
    if (take && take.autoStopped) return AUTO_STOP_MESSAGE;
    return "";
  }

  function markTranscribing(take) {
    const limitReached = !!(take && take.limitReached);
    setStatus(RECORDER_STATES.TRANSCRIBING, {
      error: "",
      message: takeNotice(take),
      limitReached,
      elapsedMs: limitReached ? RECORDING_MAX_MS : state.elapsedMs,
    });
  }

  function queueUpload(blob, mimeType, take) {
    persistKeptRecording(blob, mimeType);
    if (!audioStoreUsable || !audioStore) {
      beginUpload(blob, mimeType, take, false);
      return;
    }
    markTranscribing(take);
    let put;
    try {
      put = audioStore.put({
        kind: RECORDING_KIND,
        key: state.sessionId,
        sessionId: state.sessionId,
        blob,
        mimeType,
      });
    } catch {
      audioStoreUsable = false;
      beginUpload(blob, mimeType, take, true);
      return;
    }
    Promise.resolve(put).then(
      () => beginUpload(blob, mimeType, take, true),
      () => {
        audioStoreUsable = false;
        beginUpload(blob, mimeType, take, true);
      },
    );
  }

  function beginUpload(blob, mimeType, take, statusAlreadySet) {
    const limitReached = !!(take && take.limitReached);
    const upload = {
      done: false,
      controller: null,
      timer: null,
      limitReached,
      noticeMessage: takeNotice(take),
    };
    activeUpload = upload;

    if (!statusAlreadySet) markTranscribing(take);

    if (typeof AbortControllerCtor === "function") {
      try {
        upload.controller = new AbortControllerCtor();
      } catch {
        upload.controller = null;
      }
    }
    upload.timer = scheduleTimer(
      () => handleUploadTimeout(upload),
      TRANSCRIPTION_TIMEOUT_MS,
    );

    if (typeof fetchFn !== "function") {
      finishUploadError(upload, "failed", FAILED_MESSAGE);
      return;
    }
    const url = `/sessions/${encodeURIComponent(state.sessionId)}/transcriptions`;
    const options = {
      method: "POST",
      headers: { "Content-Type": mimeType },
      body: blob,
      credentials: "same-origin",
    };
    if (upload.controller && upload.controller.signal) {
      options.signal = upload.controller.signal;
    }
    let request;
    try {
      request = fetchFn(url, options);
    } catch {
      handleUploadFailure(upload);
      return;
    }
    Promise.resolve(request).then(
      (response) => handleUploadResponse(upload, response),
      () => handleUploadFailure(upload),
    );
  }

  function handleRecorderStop(take) {
    if (activeTake !== take) return;
    activeTake = null;
    clearTimers();
    closeLevelSource();
    stopStreamTracks(stream);
    stream = null;
    const recorder = mediaRecorder;
    mediaRecorder = null;
    if (recorder) {
      try {
        recorder.ondataavailable = null;
        recorder.onstop = null;
        recorder.onerror = null;
      } catch {
        // Test doubles may not allow clearing handlers.
      }
    }
    const recordedChunks = chunks;
    chunks = [];
    const elapsed = take.limitReached
      ? RECORDING_MAX_MS
      : Math.min(Math.max(0, nowMs() - take.startedAt), RECORDING_MAX_MS);
    dispatchRecordingEnd(take);
    if (take.cancelled || take.failed) return;
    const blob = makeBlob(recordedChunks, take.mimeType);
    queueUpload(blob, take.mimeType, take);
  }

  function handleRecorderError(take) {
    if (activeTake !== take) return;
    take.failed = true;
    activeTake = null;
    clearTimers();
    closeLevelSource();
    stopStreamTracks(stream);
    stream = null;
    const recorder = mediaRecorder;
    mediaRecorder = null;
    if (recorder) {
      try {
        if (recorder.state !== "inactive" && typeof recorder.stop === "function") {
          recorder.stop();
        }
      } catch {
        // ignore
      }
    }
    chunks = [];
    dispatchRecordingEnd(take);
    setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
      error: "recording-failed",
      message: RECORDING_FAILED_MESSAGE,
      elapsedMs: 0,
      limitReached: false,
    });
  }

  function mapMicrophoneError(error) {
    const name = error && error.name ? String(error.name) : "";
    if (
      name === "NotAllowedError" ||
      name === "PermissionDeniedError" ||
      name === "SecurityError"
    ) {
      return { code: "permission-denied", message: PERMISSION_DENIED_MESSAGE };
    }
    if (
      name === "NotFoundError" ||
      name === "DevicesNotFoundError" ||
      name === "OverconstrainedError"
    ) {
      return { code: "no-microphone", message: NO_MICROPHONE_MESSAGE };
    }
    return {
      code: "microphone-unavailable",
      message: MICROPHONE_UNAVAILABLE_MESSAGE,
    };
  }

  async function start() {
    if (
      state.status === RECORDER_STATES.ASKING ||
      state.status === RECORDER_STATES.RECORDING ||
      state.status === RECORDER_STATES.TRANSCRIBING
    ) {
      return getState();
    }
    if (initialLoad) {
      await initialLoad;
      if (
        state.status === RECORDER_STATES.ASKING ||
        state.status === RECORDER_STATES.RECORDING ||
        state.status === RECORDER_STATES.TRANSCRIBING
      ) {
        return getState();
      }
    }
    if (keptRecording) {
      setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
        error: "kept-recording",
        message: KEPT_FIRST_MESSAGE,
        canRetry: true,
      });
      return getState();
    }
    patchState({
      error: "",
      message: "",
      elapsedMs: 0,
      limitReached: false,
    });

    const mediaDevices = nav && nav.mediaDevices;
    const getUserMedia =
      mediaDevices && typeof mediaDevices.getUserMedia === "function"
        ? mediaDevices.getUserMedia.bind(mediaDevices)
        : null;
    if (!MediaRecorderCtor || !getUserMedia) {
      setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
        error: "unsupported",
        message: UNSUPPORTED_MESSAGE,
      });
      return getState();
    }
    const mimeType = preferredMimeType(MediaRecorderCtor);
    if (!mimeType) {
      setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
        error: "unsupported",
        message: UNSUPPORTED_MESSAGE,
      });
      return getState();
    }

    const take = {
      cancelled: false,
      failed: false,
      started: false,
      endDispatched: false,
      limitReached: false,
      autoStopped: false,
      mimeType,
      startedAt: 0,
    };
    activeTake = take;
    setStatus(RECORDER_STATES.ASKING, { error: "", message: "" });

    let mediaStream;
    try {
      mediaStream = await getUserMedia({ audio: true });
    } catch (error) {
      if (activeTake !== take || take.cancelled) return getState();
      activeTake = null;
      const mapped = mapMicrophoneError(error);
      setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
        error: mapped.code,
        message: mapped.message,
      });
      return getState();
    }
    if (activeTake !== take || take.cancelled) {
      stopStreamTracks(mediaStream);
      return getState();
    }
    stream = mediaStream;

    try {
      mediaRecorder = new MediaRecorderCtor(mediaStream, {
        mimeType,
        audioBitsPerSecond: AUDIO_BITS_PER_SECOND,
      });
    } catch {
      stopStreamTracks(stream);
      stream = null;
      activeTake = null;
      setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
        error: "unsupported",
        message: UNSUPPORTED_MESSAGE,
      });
      return getState();
    }

    chunks = [];
    mediaRecorder.ondataavailable = (event) => {
      if (event && event.data != null) chunks.push(event.data);
    };
    mediaRecorder.onstop = () => handleRecorderStop(take);
    mediaRecorder.onerror = () => handleRecorderError(take);

    take.startedAt = nowMs();
    try {
      if (typeof mediaRecorder.start === "function") mediaRecorder.start();
    } catch {
      stopStreamTracks(stream);
      stream = null;
      mediaRecorder = null;
      activeTake = null;
      setStatus(RECORDER_STATES.MESSAGE_SHOWN, {
        error: "recording-failed",
        message: RECORDING_FAILED_MESSAGE,
      });
      return getState();
    }

    take.started = true;
    silenceDetector = createSilenceDetector();
    lastLevelRunning = null;
    lastLevelDiagnostics = null;
    if (levelSourceFactory) {
      try {
        levelHandle = levelSourceFactory(stream);
      } catch {
        levelHandle = null;
      }
    }
    setStatus(RECORDER_STATES.RECORDING, {
      error: "",
      message: "",
      elapsedMs: 0,
      limitReached: false,
    });
    dispatchDomEvent(RECORDING_START_EVENT);
    scheduleRecordingTimers(take);
    scheduleLevelSampling(take);
    return getState();
  }

  async function stop() {
    if (state.status !== RECORDER_STATES.RECORDING || !activeTake) {
      return waitForSettle();
    }
    const take = activeTake;
    stopRecording(take);
    return waitForSettle();
  }

  async function cancel() {
    if (state.status === RECORDER_STATES.ASKING) {
      if (activeTake) {
        activeTake.cancelled = true;
        activeTake = null;
      }
      setStatus(RECORDER_STATES.IDLE, {
        error: "",
        message: "",
        elapsedMs: 0,
        limitReached: false,
      });
      return getState();
    }
    if (state.status !== RECORDER_STATES.RECORDING || !activeTake) {
      return getState();
    }
    const take = activeTake;
    take.cancelled = true;
    activeTake = null;
    clearTimers();
    closeLevelSource();
    stopStreamTracks(stream);
    stream = null;
    const recorder = mediaRecorder;
    mediaRecorder = null;
    chunks = [];
    if (recorder) {
      try {
        if (recorder.state !== "inactive" && typeof recorder.stop === "function") {
          recorder.stop();
        }
      } catch {
        // ignore
      }
    }
    dispatchRecordingEnd(take);
    setStatus(RECORDER_STATES.IDLE, {
      error: "",
      message: "",
      elapsedMs: 0,
      limitReached: false,
    });
    return getState();
  }

  async function retry() {
    if (
      state.status === RECORDER_STATES.ASKING ||
      state.status === RECORDER_STATES.RECORDING ||
      state.status === RECORDER_STATES.TRANSCRIBING
    ) {
      return getState();
    }
    if (!keptRecording) return getState();
    beginUpload(
      keptRecording.blob,
      keptRecording.mimeType,
      { limitReached: false },
      false,
    );
    return waitForSettle();
  }

  async function discard() {
    if (
      state.status === RECORDER_STATES.ASKING ||
      state.status === RECORDER_STATES.RECORDING ||
      state.status === RECORDER_STATES.TRANSCRIBING
    ) {
      return getState();
    }
    const hadKept = keptRecording != null || state.canRetry;
    removeKeptMemory();
    if (hadKept || audioStoreUsable) {
      try {
        await removeKeptFromStore();
      } catch {
        // discard must still clear the page state
      }
    }
    setStatus(RECORDER_STATES.IDLE, {
      error: "",
      message: "",
      elapsedMs: 0,
      limitReached: false,
      canRetry: false,
    });
    return getState();
  }

  function dispose() {
    disposed = true;
    clearTimers();
    clearKeptExpiryTimer();
    if (doc && typeof doc.removeEventListener === "function") {
      try {
        doc.removeEventListener(AUDIO_CLEAR_EVENT, handleAudioClear);
      } catch {
        // ignore
      }
    }
    if (activeUpload) {
      const upload = activeUpload;
      upload.done = true;
      activeUpload = null;
      if (upload.timer != null && typeof clearTimer === "function") {
        try {
          clearTimer(upload.timer);
        } catch {
          // ignore
        }
      }
      abortUpload(upload);
    }
    if (activeTake) {
      const take = activeTake;
      take.cancelled = true;
      activeTake = null;
      closeLevelSource();
      stopStreamTracks(stream);
      stream = null;
      const recorder = mediaRecorder;
      mediaRecorder = null;
      chunks = [];
      if (recorder) {
        try {
          if (recorder.state !== "inactive" && typeof recorder.stop === "function") {
            recorder.stop();
          }
        } catch {
          // ignore
        }
      }
      dispatchRecordingEnd(take);
      setStatus(RECORDER_STATES.IDLE, {
        error: "",
        message: "",
        elapsedMs: 0,
        limitReached: false,
      });
      return;
    }
    closeLevelSource();
    stopStreamTracks(stream);
    stream = null;
  }

  function subscribe(listener) {
    if (typeof listener !== "function") return () => {};
    listeners.push(listener);
    return () => {
      const index = listeners.indexOf(listener);
      if (index >= 0) listeners.splice(index, 1);
    };
  }

  function getDiagnostics() {
    let running = lastLevelRunning;
    if (levelHandle && typeof levelHandle.isRunning === "function") {
      try {
        running = Boolean(levelHandle.isRunning());
      } catch {
        running = false;
      }
    }
    let level = lastLevelDiagnostics;
    if (
      silenceDetector &&
      typeof silenceDetector.getDiagnostics === "function"
    ) {
      try {
        level = silenceDetector.getDiagnostics();
      } catch {
        // keep the last snapshot
      }
    }
    return { levelRunning: running, level };
  }

  if (doc && typeof doc.addEventListener === "function") {
    try {
      doc.addEventListener(AUDIO_CLEAR_EVENT, handleAudioClear);
    } catch {
      // Sign-out notifications are best-effort.
    }
  }
  initialLoad = loadKeptRecording();

  return {
    getState,
    getDiagnostics,
    start,
    stop,
    cancel,
    retry,
    discard,
    dispose,
    subscribe,
  };
}
