-- speech_usage: append-only event log for speech requests (LB6). A cost the
-- provider has not reported is NULL (unknown) -- never an estimate or zero.
-- NUMERIC(18,10) because a one-second transcription can cost about $0.000003.
-- No audio or transcript text is stored here.
CREATE TABLE speech_usage (
    id                      UUID PRIMARY KEY,
    session_id              UUID NOT NULL REFERENCES sessions (session_id),
    agent_definition_id     UUID NOT NULL REFERENCES agent_definition (id),
    payer_iss               TEXT NOT NULL,
    payer_sub               TEXT NOT NULL,
    direction               TEXT NOT NULL CHECK (direction IN ('speech_to_text', 'text_to_speech')),
    model                   TEXT NOT NULL,
    requested_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    generation_id           TEXT NULL,
    cost_usd                NUMERIC(18, 10) NULL CHECK (cost_usd >= 0),
    unknown_cost_flagged_at TIMESTAMPTZ NULL
);

CREATE INDEX idx_speech_usage_requested_at ON speech_usage (requested_at);

CREATE INDEX idx_speech_usage_unknown_cost ON speech_usage (requested_at) WHERE cost_usd IS NULL;
