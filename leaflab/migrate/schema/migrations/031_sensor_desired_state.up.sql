-- Migration 031: what the owner wants of a board's sensors, kept apart from
-- what the board last accepted, plus retired sensors.

-- One row per owner change to one field of one sensor, so a later rename never
-- replaces a waiting rewire. The open row (valid_to IS NULL) is the wanted
-- value; it closes when superseded or rejected.
CREATE TABLE sensor_desired_change (
    sensor_desired_change_id BIGSERIAL   PRIMARY KEY,
    board_id                 BIGINT      NOT NULL REFERENCES board(board_id) ON DELETE RESTRICT,
    -- NULL for a sensor the board has not reported yet.
    sensor_id                BIGINT      REFERENCES sensor(sensor_id) ON DELETE RESTRICT,
    -- 'sensor:<id>', or a hardware identity while sensor_id is NULL.
    target_key               TEXT        NOT NULL,
    field                    TEXT        NOT NULL
        CHECK (field IN ('name', 'wiring', 'enabled', 'poll_interval', 'add')),
    value                    JSONB       NOT NULL,
    -- First and latest device_config.version that carried the change; NULL until sent.
    first_sent_version       BIGINT,
    last_sent_version        BIGINT,
    accepted_at              TIMESTAMPTZ,
    -- Set only for a rejection other than stale_version.
    rejected_at              TIMESTAMPTZ,
    rejection_reason         TEXT,
    valid_from               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                 TIMESTAMPTZ
);

CREATE UNIQUE INDEX idx_sensor_desired_change_current
    ON sensor_desired_change(board_id, target_key, field) WHERE valid_to IS NULL;
CREATE INDEX idx_sensor_desired_change_sensor_id ON sensor_desired_change(sensor_id);

-- A sensor is retired while it has an open row here.
CREATE TABLE sensor_retirement_history (
    sensor_retirement_history_id BIGSERIAL   PRIMARY KEY,
    sensor_id                    BIGINT      NOT NULL REFERENCES sensor(sensor_id) ON DELETE RESTRICT,
    valid_from                   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                     TIMESTAMPTZ
);

CREATE UNIQUE INDEX idx_sensor_retirement_history_current
    ON sensor_retirement_history(sensor_id) WHERE valid_to IS NULL;
CREATE INDEX idx_sensor_retirement_history_sensor_id ON sensor_retirement_history(sensor_id);

-- A sensor displaced from its name keeps it for its own history, so only the
-- sensor currently holding a name must be unique on its board.
ALTER TABLE sensor ADD COLUMN holds_name BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE sensor DROP CONSTRAINT sensor_board_id_name_key;
CREATE UNIQUE INDEX sensor_board_id_name_key ON sensor(board_id, name) WHERE holds_name;
