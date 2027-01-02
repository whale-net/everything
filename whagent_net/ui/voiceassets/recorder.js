// Browser speech recording state machine for the session composer.
// All browser APIs, the clock and fetch are injected so Node tests can
// drive every state without a DOM or microphone.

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

/**
 * Creates the recorder state machine.
 *
 * Dependencies are injected: sessionId, MediaRecorder, navigator (for
 * getUserMedia/mediaDevices), document (for dispatching DOM events),
 * fetch, now, setTimeout, clearTimeout.
 */
export function createRecorder(deps = {}) {
  const state = {
    status: RECORDER_STATES.IDLE,
    sessionId: deps.sessionId || "",
    error: "",
    message: "",
    elapsedMs: 0,
  };

  return {
    getState() {
      return { ...state };
    },
    async start() {
      return state;
    },
    async stop() {
      return state;
    },
    async cancel() {
      return state;
    },
    dispose() {},
  };
}
