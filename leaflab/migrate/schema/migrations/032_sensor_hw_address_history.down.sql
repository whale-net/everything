-- Uniqueness returns: of the sensors sharing an address, only the current (else
-- newest) one keeps it.
DROP INDEX IF EXISTS idx_sensor_hw_address;

UPDATE sensor s SET i2c_address = NULL
WHERE s.i2c_address IS NOT NULL AND EXISTS (
    SELECT 1 FROM sensor o
    WHERE o.board_id = s.board_id AND o.i2c_address = s.i2c_address
      AND o.sensor_type_id = s.sensor_type_id AND o.mux_path::text = s.mux_path::text
      AND (o.holds_name, o.sensor_id) > (s.holds_name, s.sensor_id)
);

CREATE UNIQUE INDEX idx_sensor_hw_address
    ON sensor(board_id, i2c_address, sensor_type_id, (mux_path::text))
    WHERE i2c_address IS NOT NULL;
