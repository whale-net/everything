// Browser loudness source for auto-stop: an AnalyserNode on the recording's
// MediaStream, sampled as the RMS of a ~50 ms window. The recorder owns the
// sampling timer and closes the handle on every recording end path.
// Browser-only; Node tests inject a scripted level source.

// 2048 samples is ~43-46 ms at the 44.1-48 kHz rates browsers use.
const WINDOW_SAMPLES = 2048;
const SILENT_GAIN = 0;
// Retry resume() on later gestures when autoplay policy kept the context
// suspended when the recorder was created outside a click gesture.
const UNLOCK_EVENTS = [
  "pointerdown",
  "mousedown",
  "touchstart",
  "keydown",
  "click",
];

function resolveAudioContext(options) {
  if (options && typeof options.AudioContext === "function") {
    return options.AudioContext;
  }
  if (typeof globalThis === "undefined") return null;
  const ctor = globalThis.AudioContext || globalThis.webkitAudioContext;
  return typeof ctor === "function" ? ctor : null;
}

function resolveDocument(options) {
  if (options && options.document) return options.document;
  if (typeof globalThis === "undefined") return null;
  return globalThis.document || null;
}

/**
 * Returns { sample(), isRunning(), close() } for a recording stream, or null
 * when the browser cannot build the analyser (recording then runs without
 * auto-stop). `options.context` reuses an AudioContext already unlocked on
 * the click gesture; otherwise one is built from `options.AudioContext`.
 */
export function createLevelSource(stream, options = {}) {
  if (!stream) return null;
  const AudioContextCtor = resolveAudioContext(options);
  const providedContext = options.context || null;
  if (!providedContext && !AudioContextCtor) return null;
  let context = null;
  let source = null;
  let analyser = null;
  let gain = null;
  let buffer = null;
  let closed = false;
  let gestureDocument = null;
  let onGesture = null;

  function resumeContext() {
    if (closed || !context) return;
    if (context.state === "running" || context.state === "closed") return;
    if (typeof context.resume !== "function") return;
    try {
      const pending = context.resume();
      if (pending && typeof pending.catch === "function") {
        pending.catch(() => {});
      }
    } catch {
      // A suspended context reports zero levels until a later gesture resumes.
    }
  }

  function detachGestureListeners() {
    if (!gestureDocument || !onGesture) return;
    for (const name of UNLOCK_EVENTS) {
      try {
        gestureDocument.removeEventListener(name, onGesture, true);
      } catch {
        // ignore
      }
    }
    gestureDocument = null;
    onGesture = null;
  }

  function isRunning() {
    return !closed && context !== null && context.state === "running";
  }

  function closeContext() {
    if (context && typeof context.close === "function") {
      try {
        context.close();
      } catch {
        // Closing the context is best-effort.
      }
    }
  }

  try {
    context = providedContext || new AudioContextCtor();
    onGesture = () => {
      resumeContext();
    };
    gestureDocument = resolveDocument(options);
    if (
      gestureDocument &&
      typeof gestureDocument.addEventListener === "function"
    ) {
      for (const name of UNLOCK_EVENTS) {
        try {
          gestureDocument.addEventListener(name, onGesture, true);
        } catch {
          // ignore
        }
      }
    } else {
      gestureDocument = null;
    }
    resumeContext();
    source = context.createMediaStreamSource(stream);
    analyser = context.createAnalyser();
    analyser.fftSize = WINDOW_SAMPLES;
    // A zero-gain run to the destination pulls the graph without echoing
    // the microphone to the speakers.
    gain = context.createGain();
    gain.gain.value = SILENT_GAIN;
    source.connect(analyser);
    analyser.connect(gain);
    gain.connect(context.destination);
    buffer = new Float32Array(analyser.fftSize);
  } catch {
    detachGestureListeners();
    closeContext();
    context = null;
    return null;
  }

  return {
    sample() {
      if (closed || !analyser || !buffer) return 0;
      if (!isRunning()) return 0;
      try {
        analyser.getFloatTimeDomainData(buffer);
      } catch {
        return 0;
      }
      let sum = 0;
      for (let i = 0; i < buffer.length; i += 1) {
        sum += buffer[i] * buffer[i];
      }
      return Math.sqrt(sum / buffer.length);
    },
    isRunning,
    close() {
      if (closed) return;
      closed = true;
      detachGestureListeners();
      for (const [node, method] of [
        [source, "disconnect"],
        [analyser, "disconnect"],
        [gain, "disconnect"],
        [context, "close"],
      ]) {
        try {
          if (node && typeof node[method] === "function") node[method]();
        } catch {
          // Closing the analyser is best-effort.
        }
      }
      source = null;
      analyser = null;
      gain = null;
      context = null;
      buffer = null;
    },
  };
}
