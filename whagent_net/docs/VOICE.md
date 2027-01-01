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
