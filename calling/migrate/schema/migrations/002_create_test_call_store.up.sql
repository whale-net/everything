-- calling's test-call storage: the tester list, the call record, live state,
-- per-part charges and the stop switch. Holds no phone number: the number is
-- read from Keycloak in the dialling step and never written here.

-- Testers who agreed to be called. Entries are ended, never deleted.
CREATE TABLE IF NOT EXISTS tester_entry (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tester_iss      TEXT        NOT NULL,
    tester_sub      TEXT        NOT NULL,
    agreed_at       TIMESTAMPTZ NOT NULL,
    wording_version TEXT        NOT NULL,
    added_by_iss    TEXT        NOT NULL,
    added_by_sub    TEXT        NOT NULL,
    ended_at        TIMESTAMPTZ,
    CHECK (ended_at IS NULL OR ended_at >= agreed_at)
);

-- At most one current entry per tester.
CREATE UNIQUE INDEX IF NOT EXISTS tester_entry_one_current
    ON tester_entry (tester_iss, tester_sub) WHERE ended_at IS NULL;

-- One row per test call. id is calling's own key, made before anything is
-- dialled. Twilio's id and status sit beside it and are never the key.
CREATE TABLE IF NOT EXISTS test_call (
    id                    UUID        PRIMARY KEY,
    direction             TEXT        NOT NULL CHECK (direction IN ('outbound', 'inbound')),
    -- The tester is both the person acted for and the payer, in separate fields.
    acted_for_iss         TEXT        NOT NULL,
    acted_for_sub         TEXT        NOT NULL,
    payer_iss             TEXT        NOT NULL,
    payer_sub             TEXT        NOT NULL,
    CHECK (acted_for_iss = payer_iss AND acted_for_sub = payer_sub),
    started_by_iss        TEXT        NOT NULL,
    started_by_sub        TEXT        NOT NULL,
    -- Always empty on a test call; never filled with the operator.
    requesting_service    TEXT        CHECK (requesting_service IS NULL),
    whagent_net_session_id TEXT       NOT NULL,
    round_name            TEXT        NOT NULL,
    -- Key from the operator's form: a repeated start gives one call.
    start_key             TEXT        NOT NULL UNIQUE,
    -- Reservation = ring time + maximum length, fixed before dialling.
    ring_seconds          INTEGER     NOT NULL CHECK (ring_seconds > 0),
    max_seconds           INTEGER     NOT NULL CHECK (max_seconds BETWEEN 1 AND 600),
    reserved_seconds      INTEGER     NOT NULL,
    CHECK (reserved_seconds = ring_seconds + max_seconds),
    -- UTC day of admission, the unit the daily limits count in.
    day_utc               DATE        NOT NULL,
    requested_at          TIMESTAMPTZ NOT NULL,
    dial_claimed_at       TIMESTAMPTZ,
    ringing_at            TIMESTAMPTZ,
    picked_up_at          TIMESTAMPTZ,
    ended_at              TIMESTAMPTZ,
    -- requested: admitted, not yet dialled. dialling: dial claimed.
    -- may_still_be_live: Twilio has not reported an end and the dial result
    -- or the call's end is unknown.
    state                 TEXT        NOT NULL CHECK (state IN (
        'requested', 'dialling', 'ringing', 'live', 'may_still_be_live', 'ended')),
    CHECK ((state = 'ended') = (ended_at IS NOT NULL)),
    outcome               TEXT        CHECK (outcome IN (
        'completed', 'no_answer', 'voicemail', 'declined', 'failed', 'cancelled', 'unknown')),
    CHECK (outcome IS NULL OR state = 'ended'),
    CHECK (state <> 'ended' OR outcome IS NOT NULL),
    reason                TEXT,
    session_closed        BOOLEAN     NOT NULL DEFAULT FALSE,
    twilio_call_sid       TEXT        UNIQUE,
    twilio_status         TEXT
);

-- A tester has at most one live or may-still-be-live call.
CREATE UNIQUE INDEX IF NOT EXISTS test_call_one_open_per_tester
    ON test_call (acted_for_iss, acted_for_sub)
    WHERE state IN ('requested', 'dialling', 'ringing', 'live', 'may_still_be_live');

-- Daily limits count calls and reserved seconds per UTC day.
CREATE INDEX IF NOT EXISTS test_call_day_idx ON test_call (day_utc);

-- Live state, stored as it changes.
CREATE TABLE IF NOT EXISTS test_call_live (
    call_id             UUID        PRIMARY KEY REFERENCES test_call (id),
    live_session_id     TEXT,
    opening_done        BOOLEAN     NOT NULL DEFAULT FALSE,
    must_end_by         TIMESTAMPTZ NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- One row per part of a call's cost. A part with no reported amount is
-- unknown, never zero.
CREATE TABLE IF NOT EXISTS test_call_charge (
    call_id     UUID          NOT NULL REFERENCES test_call (id),
    part        TEXT          NOT NULL CHECK (part IN (
        'line', 'conversation_relay', 'voicemail_detection')),
    status      TEXT          NOT NULL CHECK (status IN ('reported', 'unknown')),
    amount      NUMERIC(14, 6) CHECK (amount IS NULL OR amount >= 0),
    currency    TEXT,
    source      TEXT,
    PRIMARY KEY (call_id, part),
    CHECK ((status = 'reported') = (amount IS NOT NULL)),
    CHECK ((status = 'reported') = (currency IS NOT NULL AND source IS NOT NULL))
);

-- The single stop switch. Seeded stopped, so calling refuses new calls until
-- the operator turns it on.
CREATE TABLE IF NOT EXISTS stop_switch (
    id            SMALLINT    PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    stopped       BOOLEAN     NOT NULL,
    changed_by_iss TEXT,
    changed_by_sub TEXT,
    changed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO stop_switch (id, stopped) VALUES (1, TRUE)
    ON CONFLICT (id) DO NOTHING;
