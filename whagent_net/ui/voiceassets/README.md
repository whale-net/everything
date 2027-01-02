# voiceassets

Browser-held speech audio for the whagent-net session page: the ES modules
that keep audio in the operator's browser and the Go package that serves
them under `/static/voice/`.

## What is stored

Each entry is one audio recording kept in IndexedDB (database
`whagent-voice`, object store `entries`; object store `meta` holds the
owning user key): the audio `Blob`, its `mimeType`, the `kind`
(`"recording"` for a spoken prompt, `"reply"` for generated speech), a
caller-chosen `key`, the `sessionId` it belongs to, the time it was first
written, and an optional small `meta` object. Recording entries are keyed by
session; reply speech is one entry per part, keyed by the reply's event id
and its code-point offset, with `meta` holding the next offset and done flag
so a replay knows the whole chain without asking the server. Entries are
scoped to one signed-in user, identified by their issuer and subject.

## How long it lives

An entry expires 24 hours after it was first written. Writing an entry again
does not extend its life, and replaying a reply reads the kept entries
without writing them again. Changing the speech model or voice does not
replace audio already kept: only parts generated after the change use the new
settings.

## When it is removed

- On any read that finds the entry 24 hours old or older: it is not returned
  and is deleted.
- By `purgeExpired()`, which runs on page load and periodically (every five
  minutes) while the page stays open.
- On sign-out (`signout.js`): clicking `/logout` clears all stored audio
  before navigating, bounded by a short timeout, and tells other open tabs to
  drop audio held in memory and stop playback.
- When the store is opened by a different user: everything left by the
  previous user is deleted first.
- When the operator discards a kept recording, or when a transcription
  succeeds.

If IndexedDB is unavailable (some private windows), the store reports that
and holds audio in memory for the life of the page only. A reply replay uses
every kept part it has and requests only a missing or expired part; a failed
or full store never interrupts playback, that part is simply requested again
next time.

## How to inspect it

Open the browser's DevTools and go to **Application > Storage > IndexedDB >
`whagent-voice`**, then the `entries` object store. It lists each entry with
its `kind`, `key`, `sessionId`, `mimeType`, `createdAt`, optional `meta`
and `blob`; deleting the database there is safe.
