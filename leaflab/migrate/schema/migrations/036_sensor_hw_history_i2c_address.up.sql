-- Migration 036: wiring history carries the I2C address. NULL means unknown:
-- closed periods, and rows written without an address.
ALTER TABLE sensor_hw_history ADD COLUMN i2c_address SMALLINT;

-- The open period is the current wiring, so its address is the sensor's.
UPDATE sensor_hw_history h
SET i2c_address = s.i2c_address
FROM sensor s
WHERE s.sensor_id = h.sensor_id AND h.valid_to IS NULL;
