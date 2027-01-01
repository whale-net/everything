-- Migration 041: setup help conversation pointer per user, and the shared
-- daily message counter.

-- One row per user whose setup help conversation has been started by
-- leaflab-ui. next_turn is the next free whagent turn number for the
-- session named by whagent_session_id.
CREATE TABLE setup_help_conversation (
    leaflab_user_id     BIGINT      PRIMARY KEY REFERENCES leaflab_user(leaflab_user_id) ON DELETE CASCADE,
    whagent_session_id  TEXT        NOT NULL,
    next_turn           INTEGER     NOT NULL DEFAULT 1,
    session_replaced    BOOLEAN     NOT NULL DEFAULT FALSE,
    session_started_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- One row per UTC day; the daily message limit across all users is enforced
-- by a single conditional upsert on this row, so concurrent sends cannot
-- overshoot it.
CREATE TABLE setup_help_daily_usage (
    usage_date  DATE        PRIMARY KEY,
    messages    INTEGER     NOT NULL DEFAULT 0,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
