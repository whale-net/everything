# Voice

Speech runs outside Temporal and outside turns, so its cost records and
transcriptions are described here rather than in ARCHITECTURE.md.

## Cost records

Speech costs are stored in `speech_usage`, an append-only event log
(migration 032) with no SCD2 columns and no audio or transcript text. Each
row names the session, the agent definition open when the request began,
the payer (`payer_iss`, `payer_sub`), the direction (`speech_to_text` or
`text_to_speech`), the model and the request time.

A cost the provider has not reported is `NULL` — unknown, never an estimate
or zero. A reported cost of `0` is stored as `0`. The column is
`NUMERIC(18,10)` because a one-second transcription can cost about
$0.000003. A request is opened before the provider call with NULL cost and
settled afterwards; a request the provider is known not to have charged is
discarded. Stale unknown-cost rows (NULL cost past the threshold) can be
counted and flagged once without changing their cost.

`SpeechReport` aggregates `speech_usage` by UTC calendar period
(`UsagePeriod`) and direction, returning request count, unknown-cost count
and the sum of known costs (nil when none is known), plus an ungrouped
total per direction. Private sessions the caller may not read are left
out.

## Transcription

`TranscribeSpeech` on `api` (browser → `ui`'s same-origin transcription
route → gRPC `TranscribeSpeech` → `llm.Client.Transcribe` → OpenRouter
`audio/transcriptions`) turns a recording into editable text. It runs
outside Temporal and does not send a turn.

Access and session status are checked with the same helper as `SendTurn`
(unknown or unreadable session is NOT_FOUND, missing control is
PERMISSION_DENIED, a terminal session is FAILED_PRECONDITION). The request
rejects empty audio, a MIME type other than `audio/webm` or `audio/mp4`, and
anything over 16 MiB (`MaxSpeechAudioBytes`; `api` sets its gRPC receive
limit to 17 MiB so a 5-minute recording fits). The model comes from
`WHAGENT_SPEECH_TRANSCRIPTION_MODEL`, and `WHAGENT_SPEECH_RESTRICT_PROVIDERS`
adds OpenRouter's `provider.zdr` restriction.

Before calling the provider, `api` opens a `speech_usage` row with the
caller as payer and a NULL cost. The provider call and the row update
(settle, or discard when the provider reports it did not charge) run on a
context detached from the caller's cancellation with its own 60-second
limit, so a browser that disconnects still leaves the real cost on the
record. A 5xx, timeout or dropped call keeps the row (settled with the
generation id when known, cost NULL until the unknown-cost worker fills it
in); a 4xx discards it. No provider, timeout or no-speech error leaves the
message box unchanged and sends nothing. `api` keeps no audio: the bytes are
read into memory, forwarded to OpenRouter and dropped. Error messages and
logs carry no audio, transcript or provider response body.

A successful call returns the text (whitespace-only text returns empty,
meaning no speech was heard) and settles the row with the provider's
reported cost and generation id.

## Cost page and unknown costs

### Unknown cost log

The worker runs a speech cost check every 15 minutes by default
(`WHAGENT_SPEECH_COST_CHECK_INTERVAL`, at most 45 minutes) on the
`whagent-net-speech-cost` Temporal schedule. It finds every `speech_usage`
record whose `cost_usd` is still `NULL` 24 hours after `requested_at`, writes
one WARNING log entry for it, and marks it `unknown_cost_flagged_at` so later
runs, restarts, and parallel workers do not log it again. Rows with a cost
(including `0`) and rows younger than 24 hours are not logged.

Search the worker log for the message `speech cost still unknown after 24 hours`.
Each matching entry carries `record_id`, `session_id`, `model`, `direction`,
`requested_at`, and `generation_id` when the record has one.

Before flagging, each run fills costs that became available since the last
check. On the same schedule the worker lists every `speech_usage` record
whose `cost_usd` is still `NULL` and that has a `generation_id`, whatever its
age, asks OpenRouter's generation endpoint (`GET /generation?id=<id>`) for
`total_cost`, and stores a reported cost (including `0`) on the same row.
Nothing is ever estimated. A record whose cost is not available yet (404, or
no `total_cost`) stays `NULL` and is tried again on the next run. Records
without a generation id cannot be filled this way and remain unknown. Rate
limits are waited out with the server's `Retry-After`, and one record's
failure does not stop the others. Each run logs at INFO with the filled and
still-unknown counts; failed lookups log at WARNING without the response
body.

### Cost page

The cost page's "/cost" Speech section comes from `GetSpeechReport` and
shows speech_to_text and text_to_speech spend per UTC period, separate from
the model table: agent and model toggles do not change it, and speech costs
never enter the model total. Each direction shows the sum of known costs,
an "N unknown" badge when some requests have no cost, "unknown" when none is
known (never $0), and "<$0.0001" for a known amount rounding to $0.0000.
When any speech request still has no cost after 24 hours, an alert-warning
names the count for every period, even when the page has no rows. If only
the speech call fails, the model table still renders and the Speech section
says it is unavailable.

<!-- filled by the cost page task -->

## Web UI route

The standalone `ui` serves `POST /sessions/{id}/transcriptions`. It is
wrapped in `RequireAuthFunc` + `WithAccessToken` like `POST
/sessions/{id}/turns`, so the signed-in operator's own access token is
forwarded to `api`; `ui` never holds the OpenRouter key. The session
owner is checked before the body is read, and `api` re-checks control
and session state.

The request body is the raw recording, with Content-Type `audio/webm` or
`audio/mp4` (parameters such as `;codecs=opus` are allowed). Any other
content type is rejected with 415 — requiring an audio type also forces a
CORS preflight, which a cross-site form cannot pass. The body is limited
to 16 MiB with `http.MaxBytesReader` (413 when exceeded) and is read into
memory only: nothing is written to disk and audio is never logged.

A successful response is 200 JSON `{"text": "..."}`; empty text means no
speech was heard. Failures return JSON `{"error": "<plain sentence>"}`
with a status that separates not allowed (403), session ended or no
provider (409), too large (413), provider unavailable (503) and timeout
(504). Only unexpected failures are logged at ERROR, never with audio or
transcript text.

The `ui` server's `ReadTimeout` and `WriteTimeout` are 15 seconds. This
route extends both for its own connection through
`http.NewResponseController` to cover a slow phone upload plus the
60-second transcription limit; every other route keeps 15 seconds.

Production ingress limits are UNVERIFIED and would break long
recordings: nginx ingress defaults to a 1 MB body and a 60-second read
timeout. If the ingress is nginx, set
`nginx.ingress.kubernetes.io/proxy-body-size: 16m` and
`nginx.ingress.kubernetes.io/proxy-read-timeout: 90s`. Production is not
changed by this route; the release-check task has a person verify it.

## Speaking a reply

`SpeakReply` on `api` (browser → `ui`'s same-origin speech route → gRPC
`SpeakReply` → `llm.Client.Synthesize` → OpenRouter `audio/speech`) reads
aloud a stored assistant reply. The request names the session, the event id
and a code-point offset, and carries no text: `api` derives the words to
speak from the stored reply, so a caller cannot have arbitrary text spoken.

Access rules are exactly `ReadTranscript`'s: a missing identity, unknown
session, malformed id or a private session the caller cannot read gets the
same NOT_FOUND answer reading the transcript would get. It is a read, so a
session that has ended or been archived can still be listened to, and any
reader who may read the session may listen; the reader is the payer on the
`speech_usage` row. The event named must be an assistant message that is a
reply: a user message, tool event, tool-only message, unknown event id or
an event of another session is NOT_FOUND.

`speechtext.Text` decides what is spoken. Only assistant replies qualify,
including tool-loop messages with text and accepted typed JSON results.
Code blocks, tables and raw HTML are not read: each says what is on screen
("Code is on screen.", "A table is on screen.", "A result is on screen.",
"Sources are on screen.") and link addresses are replaced with "link".
Formatting symbols are dropped, and headings, paragraphs and list items end
with a pause.

`speechtext.NextPart` splits the spoken text into parts of at most
`WHAGENT_SPEECH_MAX_CHARS` code points, at a paragraph, sentence or word
boundary, cutting mid-word only when one word is longer than the limit. The
request's offset counts code points into the spoken text (0 is the start);
the response carries the audio, its MIME type, the offset to pass next and
`done`. One call makes one provider request for one part, with the provider
call and the row update detached from the caller's cancellation and limited
to 60 seconds. The server never generates ahead and keeps no audio, so a
listener who stops stops the spend at the next call. A bad offset is
INVALID_ARGUMENT.

Settings are `WHAGENT_SPEECH_MODEL` (default `hexgrad/kokoro-82m`),
`WHAGENT_SPEECH_VOICE` (default `af_heart`; voices belong to a model, so
change both together, and an empty value sends no voice) and
`WHAGENT_SPEECH_MAX_CHARS` (default 1000, allowed 100 to 10000). There is
one voice for everyone and no picker. `WHAGENT_SPEECH_RESTRICT_PROVIDERS`
adds OpenRouter's `provider.zdr` restriction to the synthesis request just
as it does to transcription.

Each call opens a `speech_usage` row with direction `text_to_speech`, the
reader as payer and a NULL cost before the provider call. Synthesis reports
no cost, so the row keeps a NULL cost and the provider's generation id
until the worker's unknown-cost pass fills the cost in later (see "Cost
records" and "Unknown cost log"). A 4xx from the provider removes the row;
a 5xx, timeout or dropped caller keeps one NULL-cost row. Provider failures
map to FAILED_PRECONDITION (no qualifying provider), DEADLINE_EXCEEDED or
UNAVAILABLE, and logs carry no audio or reply text.

### Web UI route

The standalone `ui` serves `POST /sessions/{id}/replies/{event_id}/speech`.
It is wrapped in `RequireAuthFunc` + `WithAccessToken` like `POST
/sessions/{id}/turns`, so the signed-in reader's own access token is
forwarded to `api`; `ui` never holds the OpenRouter key. It runs no owner
check of its own: anyone who can read the session may listen, and `api`
decides.

The request must be `Content-Type: application/json` with a body of at most
1 KiB containing only `{"offset": <code-point offset>}`. Any other content
type is rejected with 415 — requiring JSON forces a CORS preflight that a
cross-site form cannot pass. Unknown fields such as `text` are rejected
with 400, so a caller can never submit its own text to be spoken.

A successful response is 200 with the raw audio bytes, its audio
`Content-Type`, `X-Speech-Next-Offset`, `X-Speech-Done` and
`Cache-Control: no-store` (otherwise the browser's own HTTP cache could
keep audio past sign-out and the 24-hour limit). Failures return JSON
`{"error": "<plain sentence>"}` with a status that separates bad input
(400), not found (404), no qualifying provider (409), provider unavailable
(503) and timeout (504). Only unexpected failures are logged at ERROR,
never with reply text or audio.

This route accepts a 16 MiB gRPC response and extends its own connection's
read and write deadlines to 75 seconds to cover the api's 60-second
synthesis limit; every other route keeps the server's 15 seconds.
Production ingress must allow a 75-second response for this route;
production is not changed by this route, and the release-check task has a
person verify it.

## Recording

On the session page the session's owner can record a spoken prompt from
the microphone button inside the composer pill beside Send. The button
and its status region are absent for non-owners and ended sessions.

Recording uses `MediaRecorder` with the first supported of
`audio/webm;codecs=opus`, `audio/webm`, `audio/mp4` at 24,000 bits per
second. The browser releases the microphone as soon as a recording ends,
is cancelled, or the page is left. A recording stops by itself at 5
minutes, the page says the limit was reached, and the whole recording is
uploaded. Elapsed time is visible while recording, and the status region
announces waiting, recording, transcribing and result messages to screen
readers. There is one voice service for everyone: no model, language,
format or voice picker.

A recording also stops by itself once the speaker has finished talking, so
speaking a prompt needs no second tap on the microphone. The browser reads
the microphone's loudness about every 50 ms (`AUTO_STOP_SAMPLE_MS`) from an
AudioContext created or resumed synchronously in the microphone click
gesture, and retried on later gestures (`level_source.js` reports
`isRunning()`; the recorder does not treat a suspended context's zeros as
silence). The detector calibrates the room's noise floor from the first
400 ms of the recording (`AUTO_STOP_CALIBRATION_MS`), then counts speech as
RMS at or above `max(AUTO_STOP_SPEECH_LEVEL, floor * AUTO_STOP_NOISE_FACTOR)`
(absolute floor about 0.006 RMS, ~-44 dBFS, and three times the calibrated
noise floor). Speech counts as heard once 300 ms of it
(`AUTO_STOP_SPEECH_MS`) falls within an 800 ms window
(`AUTO_STOP_SPEECH_WINDOW_MS`), tolerating brief dropouts between syllables,
and after that 2 seconds of continuous quiet (`AUTO_STOP_SILENCE_MS`) ends
the recording exactly as the Stop button does, with the status message
"Recording stopped because you stopped speaking." Silence before any speech
has been heard never stops a recording, so the 5-minute limit and Stop and
Cancel still apply. There is no setting: auto-stop is always on for
recordings. `window.__whagentRecorder.getDiagnostics()` reports whether the
level source is running, the calibrated floor, threshold and peak level for
diagnosing a browser where auto-stop does not fire. The detector is
`whagent_net/ui/voiceassets/auto_stop.js` and the browser loudness source is
`whagent_net/ui/voiceassets/level_source.js`.

The finished recording is uploaded to `POST /sessions/{id}/transcriptions`
as the raw body with its audio content type. Success appends the text
after whatever is already in the message box and sends nothing, unless the
"Auto-send" toggle beside the recording controls is on. Auto-send is off by
default and is remembered per browser across sends, reloads and sessions;
when it is on and a transcription returns text, the whole message box is
sent as one turn through the normal composer, and a failed send keeps the
text in the box. The toggle is outside the composer form so sending does not
reset it. A denied
permission, missing microphone or unsupported browser each get their own
message, and pressing the button again retries. Failures, empty results
and uploads not finished within 60 seconds leave the message box
unchanged. A redirect to sign-in is reported as such, never shown as
HTML.

The recorder state machine lives in
`whagent_net/ui/voiceassets/recorder.js`, with browser APIs, the clock and
fetch injected so Node tests can drive it.

A finished recording is written to the browser's audio store (IndexedDB,
kind `recording`, one entry per session) before its upload starts, so
reloading during an upload loses nothing. The entry is removed when a
transcription returns text or the operator discards it, and it disappears on
its own after 24 hours, on sign-out (in this or another tab), or when the
browser evicts it.

When a transcription fails, returns no words or does not answer within 60
seconds, the page says which happened, leaves the message box unchanged and
sends nothing, and keeps the recording so Retry and Discard are offered.
Reloading the session page shows the same Retry and Discard for a kept
recording, and only that session's page shows it. Starting a new recording
while one is kept asks the operator to retry or discard it first. Retry
sends the same recording to the provider again, which is a new request and
is charged again. With the audio store unavailable, Retry still works until
the page is left.

## Listening

Anyone who may read a session can play a stored reply aloud from the play
control on each assistant reply. The page keeps one audio element for all
playback, outside `#transcript`, so live transcript updates never interrupt
it. Two tabs on one session may both play; that is accepted.

Generated speech is kept in the browser's audio store (kind `reply`), one
entry per part, keyed by the reply event id and its code-point offset, with a
small metadata object holding the next offset and done flag. Each part lives
24 hours after it was first stored; replaying a reply reads the kept parts
without writing them again, so neither replaying nor storing the same part
again extends that life. A replay starts from the beginning and uses every
kept part, requesting and storing only a missing or expired part, which also
covers a reply stopped part-way and played again. Kept reply audio follows
the same per-user clearing and sign-out removal as recordings; another tab
signing out stops playback and drops audio held in memory. A failed or full
store never interrupts playback: that part is requested again next time, and
with IndexedDB unavailable parts stay in memory for the life of the page.
Changing the speech model or voice does not replace audio already kept; only
parts generated after the change use the new settings.

A reply cannot be read aloud when a speech request fails, the audio cannot
be decoded, or no sound has started within 60 seconds of a part being needed.
Only that reply shows "Could not be read aloud" and a Retry button beside its
play control, with the route's plain error sentence when it sent one (for
example that no provider meets the deployment's restriction). Its text, the
composer and the session are unchanged, and the player keeps the failure
across transcript updates. A timeout aborts the request, and a late answer
plays nothing; a part that plays for more than 60 seconds is not a failure.
Retry resumes at the start of the first part not heard to its end and requests
the remaining parts from there; parts already heard are neither played nor
requested again. Retrying is a new speech request and is charged again, and
it counts as starting a reply, so it stops any other reply and is disabled
while recording. The failed state clears once playback starts, and pressing
the reply's play control instead starts again from the beginning. Changes are
announced to screen readers.

Every viewer of a session has a "Read replies aloud" toggle, off until turned
on and remembered per browser under the preference `read-aloud` for every
session; signing out does not clear it. While it is on, a reply that arrives
in the transcript is read aloud as soon as it appears, without waiting for the
turn to end, one reply at a time and in the order they arrived. Finished,
stopped and failed replies each move on to the next waiting one, so a reply
that cannot be spoken shows its Retry while automatic reading carries on with
the next. Replies already on the page when it loaded, or present when the
toggle is turned on, are not read. A reply is queued at most once for the
life of the page, so transcript updates, reconnects and replies that vanish
and return never read or queue a reply twice, while replies posted during a
disconnect are each read once, in order. Turning the toggle off stops
playback and empties the queue; turning it on again does not read those
replies. Starting a recording stops the current reply, and nothing waiting
starts until the recording ends or is cancelled; waiting replies stay queued
and are read then. Pressing play on a waiting reply plays it immediately and
takes it out of the queue; pressing play on any other reply interrupts the
current one, and the queue continues after it. Only the reply being played
requests speech, so waiting replies cost nothing. Two tabs on one session may
both read aloud; there is no coordination between them. Each listener's
speech requests are charged to that listener's own account (see "Cost
records").

Browsers refuse sound until the listener has acted on the page, and Safari
grants that permission per audio element, so before the first automatic
reply the page tries a short silent clip on its one audio element. If the
browser refuses, the reply and any later ones wait without requesting
speech, and the status region says "Your browser blocked sound" with one
"Play waiting replies" button. The button unlocks the same element and
reads the waiting replies in order; later replies then play without a tap.
Turning the toggle on or pressing any play control also unlocks the element
and clears that message.

## Native route

Measurements of one speech-to-speech route, taken before anything is built on
it. The route is selected on these results plus two decisions by the product
owner on 2027-01-02, marked in checks 1 and 6.

Route: `elevenlabs/realtime-v1-mini`, pinned to ElevenLabs with no fallback,
over OpenRouter Realtime (Alpha, `wss://openrouter.ai/api/alpha/realtime`).
Measured 2027-01-02 (UTC) with synthetic speech: 17 runs, USD 0.438. Runs are
made by `whagent_net/nativeprobe`; message shapes with audio and ids removed
are in `whagent_net/llm/testdata/native/`, for the latest run of each scenario
that connected. Run 17 was pinned to `openai` on purpose, to see a wrong pin refused; it
never connected and cost nothing. Run 4 stopped when a reply did not finish
within 30 s; its messages were not kept, so the cause is not recorded.

| # | Check | Result | Runs |
|---|---|---|---|
| 1 | Model and provider confirmed before audio, no alternate | Accepted by decision. `session.created` names the model (`eleven_realtime_v1_mini`) before any audio. Nothing names the provider until the charge record, which said ElevenLabs in all 10 runs where it was kept (7-16). Pinning a provider that does not serve the model was refused (HTTP 404), so a pin is not bypassed. The owner accepts the pin as confirmation. | 3-17 |
| 2 | Audio accepted while a reply plays | Met. Speech sent during a reply was transcribed and answered correctly in the 4 runs that recorded both. Runs 7 and 11 did not get a right answer; see "Asking again". | 7, 11-15 |
| 3 | A reply can be interrupted | Met. `response.cancel` ended the reply in 64-93 ms with no audio after it, 6 of 6. | 7, 11-15 |
| 4 | Both transcripts | Met. The speaker's words arrived 1-40 ms after the commit was acknowledged, in the runs whose messages were kept. The model's words came with its replies. | speaker: 6, 9, 10, 12-15; model: 5, 6, 9, 10, 12-15 |
| 5 | Only offered tools, complete arguments | Met in one run. The offered tool was called with complete arguments in `response.function_call_arguments.done`. Asked for a tool that was not offered, the model declined. | 9 |
| 6 | Required privacy in force | **Waived by decision, not proven.** Zero retention is not required for this route. It was off for the test key (`data_policy.zdr_required.other` was false in `GET /api/v1/key`), so the provider may keep audio and words. An agent that requires zero retention cannot use this route. | none |
| 7 | Account guardrails apply | Met for the one limit on this key: with a USD 1 budget it was refused a connection (HTTP 403). Other guardrails are not tested. | 1, 2 |
| 8 | Nothing generated until asked; refused speech kept out | Met, by clearing before commit or by using a new connection. Each was tried once. See "Refusing speech". | 6, 10 |
| 9 | One traceable charge per connection | Met for normal, interrupted and idle connections. See "Charges". | 3-16 |
| 10 | Closing stops billing | Met, with a tail after some interruptions. See "Charges". | 7-16 |

### Refusing speech

With `turn_detection` null the model generated nothing for three seconds
after a commit, until `response.create`.

Each of these was tried once:

- `input_audio_buffer.clear` before the commit works: the words did not reach
  a later reply.
- After a commit, speech cannot be taken back. `conversation.item.delete`
  returns `not_implemented`, and the words reached the next reply. Decide
  before committing, or close the connection before the next reply.
- A new connection accepts earlier messages as text, from both sides, and
  uses them.

### Asking again

After a cancelled reply, the first `response.create` was dropped without an
error in all 4 runs that recorded it (12-15), and a second request worked each
time. Run 11 sent one request, got no reply and timed out. In run 7 the one
request was answered, but not with the right answer. The cause is unknown;
leaving out `conversation.item.truncate` (runs 13 and 15) made no difference. A
client must wait for `response.created` and ask again when it does not come.

### Charges

- `openrouter.session.started` carries a `session_id`. `GET
  /api/v1/generation?id=<session_id>` returns one record for the connection
  with its total cost and billed milliseconds. How fast it appears was not
  measured: the first successful lookups were between 11 s and 2 min 31 s after
  a run began, which only bounds the delay.
- The charges of all 17 runs add up to the key's own usage total: both read USD
  0.438237 at 05:20:20 UTC, over seven minutes after the last connection
  closed. The key's total can lag: before runs 6-11 and 13-15 it still
  missed one or more earlier charges.
- Price: USD 0.08 per minute, billed by the millisecond, plus a small token
  charge. Idle time costs the same as speech: 75.8 s of silence was USD 0.101.
- Billing ran about 0.1 s past the close in 5 of the 10 runs measured (7-10 and
  16), and about 3.1 s past it in the other 5 (11-15). Those 5 had cancelled a
  reply. So had run 7, which had no such tail; the difference is not explained.
  The live
  `openrouter.session.cost` estimate does not include this.

### Limits and timing

- First audio came 259-287 ms after the commit was acknowledged, in the 4 kept
  replies to speech that were asked for at once (3 in run 6, 1 in run 10). Left
  out: a reply held back 3 s on purpose (run 6, 3464 ms), two whose first
  request was dropped (runs 14 and 15, about 4270 ms), and run 9, whose reply
  began with a tool call (507 ms). None of this includes the
  time to notice that the speaker has stopped.
- Opening a connection took 1.2-4.0 s.
- Audio in and out was 24 kHz 16-bit mono PCM.
- The session reports a maximum of 600 seconds. OpenRouter's documents say 30
  minutes, and 5 minutes for an idle connection. None of these was reached.
