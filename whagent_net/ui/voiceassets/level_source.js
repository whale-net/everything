// Browser loudness source for auto-stop: an AnalyserNode on the recording's
// MediaStream, sampled as the RMS of a ~50 ms window. The recorder owns the
// sampling timer and closes the handle on every recording end path.
// Browser-only; Node tests inject a scripted level source.

// 2048 samples is ~43-46 ms at the 44.1-48 kHz rates browsers use.
const WINDOW_SAMPLES = 2048;
const SILENT_GAIN = 0;

function resolveAudioContext(options) {
  if (options && typeof options.AudioContext === "function") {
    return options.AudioContext;
  }
  if (typeof globalThis === "undefined") return null;
  const ctor = globalThis.AudioContext || globalThis.webkitAudioContext;
  return typeof ctor === "function" ? ctor : null;
}

/**
 * Returns { sample(), close() } for a recording stream, or null when the
 * browser cannot build the analyser (recording then runs without auto-stop).
 */
export function createLevelSource(stream, options = {}) {
  const AudioContextCtor = resolveAudioContext(options);
  if (!AudioContextCtor || !stream) return null;
  let context = null;
  let source = null;
  let analyser = null;
  let gain = null;
  let buffer = null;
  let closed = false;
  try {
    context = new AudioContextCtor();
    if (context.state === "suspended" && typeof context.resume === "function") {
      try {
        const resumed = context.resume();
        if (resumed && typeof resumed.catch === "function") resumed.catch(() => {});
      } catch {
        // A suspended context still reports zero levels until it resumes.
      }
    }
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
    if (context && typeof context.close === "function") {
      try {
        context.close();
      } catch {
        // ignore
      }
    }
    return null;
  }

  return {
    sample() {
      if (closed || !analyser || !buffer) return 0;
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
    close() {
      if (closed) return;
      closed = true;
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
