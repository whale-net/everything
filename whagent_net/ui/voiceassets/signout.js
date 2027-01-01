// Sign-out hook for browser-held audio. Loaded on every page from
// components/layout.templ: clicking the /logout link deletes all stored
// audio before navigating, bounded by a short timeout so a stuck IndexedDB
// cannot trap the user, and tells other open tabs to drop audio held in
// memory.
//
// Scaffold: exported interface only; behaviour lands in the
// Implementation lane.

import { VOICE_AUDIO_CHANNEL, openAudioStore } from "./audio_store.js";

export const SIGNOUT_DELETE_TIMEOUT_MS = 2000;
export const VOICE_SIGNOUT_CHANNEL = VOICE_AUDIO_CHANNEL;

/**
 * Install the sign-out click hook on the layout's /logout link.
 *
 * @param {object} [options]
 * @param {Document} [options.doc]
 * @param {string} [options.userKey]     value exposed by the layout
 * @param {typeof openAudioStore} [options.openStore]
 * @param {string} [options.channelName]
 * @param {number} [options.timeoutMs]
 * @returns {() => void} uninstall callback
 */
export function installVoiceSignOut({
  doc = globalThis.document,
  userKey = "",
  openStore = openAudioStore,
  channelName = VOICE_AUDIO_CHANNEL,
  timeoutMs = SIGNOUT_DELETE_TIMEOUT_MS,
} = {}) {
  void doc;
  void userKey;
  void openStore;
  void channelName;
  void timeoutMs;
  throw new Error("voiceassets: signout.js is a scaffold stub");
}
