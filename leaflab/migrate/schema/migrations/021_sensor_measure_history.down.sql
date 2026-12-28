-- Migration 021 down: remove the sensor measure history and its trigger.
DROP TRIGGER IF EXISTS trg_sensor_measure_history ON sensor;
DROP FUNCTION IF EXISTS sensor_measure_history_sync();
DROP TABLE IF EXISTS sensor_measure_history;
