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

<!-- filled by the transcription task -->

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

<!-- filled by the cost page task -->
