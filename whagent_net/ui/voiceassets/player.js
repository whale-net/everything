// Browser playback for reading stored replies aloud on the session page.
// The audio element, fetch and clock are supplied by the caller so Node
// tests can drive every state without a DOM.

export const PLAYER_STATES = Object.freeze({
  IDLE: "idle",
  LOADING: "loading",
  PLAYING: "playing",
});

export const PLAYBACK_OUTCOMES = Object.freeze({
  FINISHED: "finished",
  STOPPED: "stopped",
  FAILED: "failed",
});

export function createPlayer(deps = {}) {
  const listeners = new Set();
  void deps;
  return {
    playReply() {},
    stop() {},
    getState() {
      return PLAYER_STATES.IDLE;
    },
    sync() {},
    onOutcome(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    dispose() {
      listeners.clear();
    },
  };
}
