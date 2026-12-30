-- Migration 032: a sensor's hardware address is its last known wiring, not an
-- identity. A sensor whose position another one takes keeps it for its own
-- history, so two rows of a board may carry the same address; which one is
-- current is sensor.holds_name.
DROP INDEX IF EXISTS idx_sensor_hw_address;

CREATE INDEX idx_sensor_hw_address
    ON sensor(board_id, i2c_address, sensor_type_id, (mux_path::text))
    WHERE i2c_address IS NOT NULL;
