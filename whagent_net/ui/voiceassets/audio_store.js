// IndexedDB-backed browser audio store: 24-hour expiry, one owner per
// signed-in user, open `kind` names ("recording" now, "reply" later).
//
// Scaffold: exported interface only; behaviour lands in the
// Implementation lane.

export const AUDIO_DB_NAME = "whagent-voice";
export const AUDIO_TTL_MS = 24 * 60 * 60 * 1000;
export const VOICE_AUDIO_CHANNEL = "whagent-voice-audio";

/**
 * @typedef {object} AudioStoreEntry
 * @property {string} kind        open kind name, e.g. "recording" or "reply"
 * @property {string} key         caller-chosen key within a kind
 * @property {string} sessionId   session the audio belongs to
 * @property {Blob} blob          the audio bytes
 * @property {string} mimeType    audio MIME type of the blob
 */

/**
 * Open the audio store for one signed-in user.
 *
 * @param {object} options
 * @param {string} options.userKey          signed-in operator's issuer + subject
 * @param {() => number} [options.now]      clock returning ms since epoch
 * @param {IDBFactory} [options.indexedDB]  IndexedDB factory
 * @returns {{
 *   persistent: boolean,
 *   put: (entry: AudioStoreEntry) => Promise<void>,
 *   get: (kind: string, key: string) => Promise<AudioStoreEntry | null>,
 *   list: (kind: string, sessionId: string) => Promise<AudioStoreEntry[]>,
 *   remove: (kind: string, key: string) => Promise<void>,
 *   purgeExpired: () => Promise<number>,
 *   clearAll: () => Promise<void>,
 * }}
 */
export function openAudioStore({ userKey, now = Date.now, indexedDB = globalThis.indexedDB } = {}) {
  void userKey;
  void now;
  void indexedDB;
  throw new Error("voiceassets: audio_store.js is a scaffold stub");
}
