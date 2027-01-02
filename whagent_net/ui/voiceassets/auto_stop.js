// Silence detector for auto-stopping a recording once the speaker stops
// talking. Pure logic with no DOM or timers: the recorder feeds it the RMS
// level of each ~50 ms audio window with the clock's timestamp.

export const AUTO_STOP_SILENCE_MS = 2000;
export const AUTO_STOP_SPEECH_MS = 300;
export const AUTO_STOP_SAMPLE_MS = 50;
// RMS of a 50 ms window below this is treated as silence, above as speech.
export const AUTO_STOP_SPEECH_LEVEL = 0.02;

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
 * `reset()` starts over. Levels below the threshold before any speech was
 * heard never fire.
 */
export function createSilenceDetector(options = {}) {
  const silenceMs = positiveNumber(options.silenceMs, AUTO_STOP_SILENCE_MS);
  const speechMs = positiveNumber(options.speechMs, AUTO_STOP_SPEECH_MS);
  const speechLevel = positiveNumber(
    options.speechLevel,
    AUTO_STOP_SPEECH_LEVEL,
  );

  let speechHeard = false;
  let aboveSince = null;
  let lastAboveAt = null;
  let quietSince = null;
  let fired = false;

  function feed(level, atMs) {
    const at = typeof atMs === "number" && Number.isFinite(atMs) ? atMs : 0;
    const value =
      typeof level === "number" && Number.isFinite(level) ? level : 0;
    if (value >= speechLevel) {
      if (aboveSince === null) aboveSince = at;
      lastAboveAt = at;
      quietSince = null;
      if (!speechHeard && at - aboveSince >= speechMs) speechHeard = true;
      return;
    }
    aboveSince = null;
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
    aboveSince = null;
    lastAboveAt = null;
    quietSince = null;
    fired = false;
  }

  return { feed, reset, shouldStop };
}
