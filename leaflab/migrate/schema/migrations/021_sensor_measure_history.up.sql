-- Migration 021: SCD2 history of a sensor's unit and sensor type.
--
-- sensor.unit and sensor.sensor_type_id are overwritten in place, which would
-- relabel readings taken before the change. sensor_measure_history keeps the
-- value in force for each interval so queries can group readings by the
-- unit and type they were taken under.

CREATE TABLE sensor_measure_history (
    history_id     BIGSERIAL PRIMARY KEY,
    sensor_id      BIGINT NOT NULL REFERENCES sensor(sensor_id) ON DELETE CASCADE,
    sensor_type_id BIGINT NOT NULL REFERENCES sensor_type(sensor_type_id),
    unit           VARCHAR(16) NOT NULL,
    valid_from     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to       TIMESTAMPTZ
);

CREATE UNIQUE INDEX idx_sensor_measure_history_current
    ON sensor_measure_history(sensor_id) WHERE valid_to IS NULL;
CREATE INDEX idx_sensor_measure_history_sensor_valid
    ON sensor_measure_history(sensor_id, valid_from);
