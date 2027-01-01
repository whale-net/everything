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

<!-- filled by the cost page task -->
