-- Migration 035: one record per submitted sensor add or rewire. An event log,
-- not SCD2: the change's status is derived from its timestamps and answer.
CREATE TABLE sensor_change (
    sensor_change_id           BIGSERIAL   PRIMARY KEY,
    board_id                   BIGINT      NOT NULL REFERENCES board(board_id) ON DELETE RESTRICT,
    kind                       TEXT        NOT NULL CHECK (kind IN ('add', 'rewire')),
    -- Requested wiring. chip_type is sensor_chip.name; an empty mux_path is the root bus.
    chip_type                  TEXT        NOT NULL,
    i2c_address                SMALLINT    NOT NULL,
    mux_path                   JSONB       NOT NULL DEFAULT '[]'::jsonb,
    -- [{"sensor_id": 1, "sensor_type": "temperature", "name": "..."}]; sensor_id
    -- is absent for a sensor the board has not reported yet.
    sensors                    JSONB       NOT NULL,
    submitted_at               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    submitted_by_user_id       BIGINT      NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    -- leaflab_api_token.id when an API token or agent submitted it; no foreign
    -- key, so the log survives credential deletion.
    submitted_by_credential_id UUID,
    -- First and latest device_config.version that carried the change; NULL until sent.
    first_sent_version         BIGINT,
    last_sent_version          BIGINT,
    -- The board's answer; NULL while waiting. stale_version is not an answer.
    answered_at                TIMESTAMPTZ,
    accepted                   BOOLEAN,
    answer_reason              TEXT,
    -- When the board first reported the sensors as requested, and when the first
    -- reading after the change arrived.
    reported_at                TIMESTAMPTZ,
    first_reading_at           TIMESTAMPTZ,
    CHECK ((answered_at IS NULL) = (accepted IS NULL))
);

CREATE INDEX idx_sensor_change_board_id ON sensor_change(board_id, sensor_change_id DESC);

-- The submission a wanted value came from; NULL for renames and whole-board pushes.
ALTER TABLE sensor_desired_change
    ADD COLUMN sensor_change_id BIGINT REFERENCES sensor_change(sensor_change_id) ON DELETE RESTRICT;
CREATE INDEX idx_sensor_desired_change_change_id
    ON sensor_desired_change(sensor_change_id) WHERE sensor_change_id IS NOT NULL;
