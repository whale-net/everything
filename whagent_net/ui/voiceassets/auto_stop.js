// Silence detector for auto-stopping a recording once the speaker stops
// talking. Pure logic with no DOM or timers: the recorder feeds it the RMS
// level of each ~50 ms audio window with the clock's timestamp.

export const AUTO_STOP_SILENCE_MS = 2000;
export const AUTO_STOP_SPEECH_MS = 300;
export const AUTO_STOP_SAMPLE_MS = 50;
// Speech may flicker below the threshold between syllables; this much of the
// speech window may still arm the detector when it falls inside this span.
export const AUTO_STOP_SPEECH_WINDOW_MS = 800;
// The room's noise floor is calibrated from the start of the recording.
export const AUTO_STOP_CALIBRATION_MS = 400;
// Speech must be at least this multiple of the calibrated noise floor.
export const AUTO_STOP_NOISE_FACTOR = 3;
// Absolute lower bound for speech RMS: ~-44 dBFS, below quiet microphone
// speech after getUserMedia's default gain control and noise suppression.
export const AUTO_STOP_SPEECH_LEVEL = 0.006;

function positiveNumber(value, fallback) {
  return typeof value === "number" && Number.isFinite(value) && value >= 0
    ? value
    : fallback;
}

/**
 * Creates a detector that reports when speech has been heard and then
 * stayed quiet for the configured silence window.
 *
 * `feed(level, atMs)` records one level sample; `shouldStop(atMs)` returns
 * true exactly once when the trailing silence has lasted long enough;
 * `reset()` starts over; `getDiagnostics()` exposes the calibrated floor,
 * threshold and peak level. Levels below the threshold before any speech was
 * heard never fire.
 */
export function createSilenceDetector(options = {}) {
  const silenceMs = positiveNumber(options.silenceMs, AUTO_STOP_SILENCE_MS);
  const speechMs = positiveNumber(options.speechMs, AUTO_STOP_SPEECH_MS);
  const speechLevel = positiveNumber(
    options.speechLevel,
    AUTO_STOP_SPEECH_LEVEL,
  );
  const speechWindowMs = positiveNumber(
    options.speechWindowMs,
    AUTO_STOP_SPEECH_WINDOW_MS,
  );
  const calibrationMs = positiveNumber(
    options.calibrationMs,
    AUTO_STOP_CALIBRATION_MS,
  );
  const noiseFactor = positiveNumber(
    options.noiseFactor,
    AUTO_STOP_NOISE_FACTOR,
  );
  const sampleMs = positiveNumber(options.sampleMs, AUTO_STOP_SAMPLE_MS);

  let speechHeard = false;
  let quietSince = null;
  let fired = false;
  let lastAboveAt = null;
  let peakLevel = 0;
  let calibrationStartAt = null;
  let calibrationSamples = [];
  let noiseFloor = null;
  let threshold = speechLevel;
  let aboveSamples = [];
  let aboveMs = 0;

  function calibrate(value, at) {
    if (noiseFloor !== null) return;
    if (calibrationStartAt === null) calibrationStartAt = at;
    calibrationSamples.push(value);
    if (at - calibrationStartAt >= calibrationMs) {
      let lowest = calibrationSamples[0];
      for (const sample of calibrationSamples) {
        if (sample < lowest) lowest = sample;
      }
      noiseFloor = lowest;
      threshold = Math.max(speechLevel, noiseFloor * noiseFactor);
    }
  }

  function pruneAbove(at) {
    while (
      aboveSamples.length > 0 &&
      at - aboveSamples[0].at > speechWindowMs
    ) {
      aboveMs -= aboveSamples[0].duration;
      aboveSamples.shift();
    }
    if (aboveMs < 0) aboveMs = 0;
  }

  function feed(level, atMs) {
    const at = typeof atMs === "number" && Number.isFinite(atMs) ? atMs : 0;
    const value =
      typeof level === "number" && Number.isFinite(level) ? level : 0;
    if (value > peakLevel) peakLevel = value;
    calibrate(value, at);
    if (value >= threshold) {
      pruneAbove(at);
      let duration = sampleMs;
      if (lastAboveAt !== null && at > lastAboveAt) {
        duration = Math.min(at - lastAboveAt, sampleMs);
      }
      aboveSamples.push({ at, duration });
      aboveMs += duration;
      lastAboveAt = at;
      quietSince = null;
      if (!speechHeard && aboveMs >= speechMs) speechHeard = true;
      return;
    }
    if (!speechHeard) return;
    if (quietSince === null) {
      quietSince = lastAboveAt === null ? at : lastAboveAt;
    }
  }

  function shouldStop(atMs) {
    if (fired || !speechHeard || quietSince === null) return false;
    const at = typeof atMs === "number" && Number.isFinite(atMs) ? atMs : 0;
    if (at - quietSince < silenceMs) return false;
    fired = true;
    return true;
  }

  function reset() {
    speechHeard = false;
    quietSince = null;
    fired = false;
    lastAboveAt = null;
    peakLevel = 0;
    calibrationStartAt = null;
    calibrationSamples = [];
    noiseFloor = null;
    threshold = speechLevel;
    aboveSamples = [];
    aboveMs = 0;
  }

  function getDiagnostics() {
    return {
      calibrated: noiseFloor !== null,
      noiseFloor,
      threshold,
      peakLevel,
      speechHeard,
    };
  }

  return { feed, reset, shouldStop, getDiagnostics };
}
