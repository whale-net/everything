-- Migration 038: when a sensor was missing from its board's sensor reports.

-- A sensor is missing from the board's most recent report while it has an open
-- row here. A sensor with no row has been in every report since this table
-- existed, including none at all.
CREATE TABLE sensor_report_absence_history (
    sensor_report_absence_history_id BIGSERIAL   PRIMARY KEY,
    sensor_id                        BIGINT      NOT NULL REFERENCES sensor(sensor_id) ON DELETE RESTRICT,
    valid_from                       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to                         TIMESTAMPTZ
);

CREATE UNIQUE INDEX idx_sensor_report_absence_history_current
    ON sensor_report_absence_history(sensor_id) WHERE valid_to IS NULL;
CREATE INDEX idx_sensor_report_absence_history_sensor_id
    ON sensor_report_absence_history(sensor_id);
