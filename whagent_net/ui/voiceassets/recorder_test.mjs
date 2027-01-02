import assert from "node:assert/strict";
import {
  RECORDER_STATES,
  RECORDING_MAX_MS,
  TRANSCRIPTION_TIMEOUT_MS,
  MIME_PREFERENCES,
  createRecorder,
} from "./recorder.js";

// Scaffold smoke checks for the recorder module's exported contract.
assert.equal(RECORDER_STATES.IDLE, "idle");
assert.equal(RECORDING_MAX_MS, 5 * 60 * 1000);
assert.equal(TRANSCRIPTION_TIMEOUT_MS, 60 * 1000);
assert.deepEqual(MIME_PREFERENCES, [
  "audio/webm;codecs=opus",
  "audio/webm",
  "audio/mp4",
]);
const recorder = createRecorder({ sessionId: "sess-1" });
assert.equal(recorder.getState().status, RECORDER_STATES.IDLE);
assert.equal(recorder.getState().sessionId, "sess-1");
