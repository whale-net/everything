# voiceassets

Browser-held speech audio for the whagent-net session page: the ES modules
that keep audio in the operator's browser and the Go package that serves
them under `/static/voice/`.

## What is stored

Each entry is one audio recording kept in IndexedDB (database
`whagent-voice`, object store `entries`; object store `meta` holds the
owning user key): the audio `Blob`, its `mimeType`, the `kind`
(`"recording"` for a spoken prompt now, `"reply"` for generated speech
later), a caller-chosen `key`, the `sessionId` it belongs to, and the time it
was first written. Entries are scoped to one signed-in user, identified by
their issuer and subject.

## How long it lives

An entry expires 24 hours after it was first written. Writing an entry again
does not extend its life.

## When it is removed

- On any read that finds the entry 24 hours old or older: it is not returned
  and is deleted.
- By `purgeExpired()`, which runs on page load and periodically (every five
  minutes) while the page stays open.
- On sign-out (`signout.js`): clicking `/logout` clears all stored audio
  before navigating, bounded by a short timeout, and tells other open tabs to
  drop audio held in memory.
- When the store is opened by a different user: everything left by the
  previous user is deleted first.
- When the operator discards a kept recording, or when a transcription
  succeeds.

If IndexedDB is unavailable (some private windows), the store reports that
and holds audio in memory for the life of the page only.

## How to inspect it

Open the browser's DevTools and go to **Application > Storage > IndexedDB >
`whagent-voice`**, then the `entries` object store. It lists each entry with
its `kind`, `key`, `sessionId`, `mimeType`, `createdAt` and `blob`; deleting
the database there is safe.
