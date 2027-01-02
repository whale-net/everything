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
