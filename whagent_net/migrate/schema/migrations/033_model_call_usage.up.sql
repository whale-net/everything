-- model_call_usage: append-only record of each model response's cost, written
-- when the response arrives (not when its turn commits), so a turn that
-- fails, is stopped, or hits a limit keeps the cost of every response it
-- received. call_id is minted before the write, so a retried write is a
-- no-op. turn_usage stays the per-turn aggregate.
CREATE TABLE model_call_usage (
    call_id                  UUID PRIMARY KEY,
    session_id               UUID NOT NULL REFERENCES sessions (session_id),
    turn                     INT NOT NULL,
    agent_definition_id      UUID NOT NULL REFERENCES agent_definition (id),
    model                    TEXT NOT NULL,
    prompt_tokens            BIGINT NOT NULL,
    completion_tokens        BIGINT NOT NULL,
    cost_usd                 NUMERIC(12, 6) NOT NULL,
    cost_estimated           BOOLEAN NOT NULL,
    generation_id            TEXT NULL,
    web_search_requests      BIGINT NOT NULL DEFAULT 0,
    web_search_count_incomplete BOOLEAN NOT NULL DEFAULT FALSE,
    recorded_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_model_call_usage_session_turn ON model_call_usage (session_id, turn);

CREATE INDEX idx_model_call_usage_recorded_at ON model_call_usage (recorded_at);
