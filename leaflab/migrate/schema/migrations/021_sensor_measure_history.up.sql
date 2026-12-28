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

-- Backfill: one open row per existing sensor. '-infinity' means the value
-- was in force before any change this table can see.
INSERT INTO sensor_measure_history (sensor_id, sensor_type_id, unit, valid_from)
SELECT sensor_id, sensor_type_id, unit, '-infinity'
FROM sensor;

-- Trigger keeps history in step with every writer of sensor.unit or
-- sensor.sensor_type_id, so no application code needs to call it.
-- Within one transaction, NOW() is fixed: a second change to the same sensor
-- rewrites the row opened earlier in that transaction instead of closing it
-- at the same instant, which would leave an empty interval.
CREATE FUNCTION sensor_measure_history_sync() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    open_row sensor_measure_history%ROWTYPE;
    has_open BOOLEAN;
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO sensor_measure_history (sensor_id, sensor_type_id, unit, valid_from)
        VALUES (NEW.sensor_id, NEW.sensor_type_id, NEW.unit, '-infinity');
        RETURN NEW;
    END IF;

    IF NEW.unit IS NOT DISTINCT FROM OLD.unit
       AND NEW.sensor_type_id IS NOT DISTINCT FROM OLD.sensor_type_id THEN
        RETURN NEW;
    END IF;

    SELECT * INTO open_row
    FROM sensor_measure_history
    WHERE sensor_id = NEW.sensor_id AND valid_to IS NULL
    FOR UPDATE;
    has_open := FOUND;

    IF has_open AND open_row.valid_from = NOW() THEN
        UPDATE sensor_measure_history
        SET sensor_type_id = NEW.sensor_type_id, unit = NEW.unit
        WHERE history_id = open_row.history_id;
        RETURN NEW;
    END IF;

    IF has_open THEN
        UPDATE sensor_measure_history
        SET valid_to = NOW()
        WHERE history_id = open_row.history_id;
    END IF;

    INSERT INTO sensor_measure_history (sensor_id, sensor_type_id, unit, valid_from)
    VALUES (NEW.sensor_id, NEW.sensor_type_id, NEW.unit, NOW());
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_sensor_measure_history
AFTER INSERT OR UPDATE OF unit, sensor_type_id ON sensor
FOR EACH ROW EXECUTE FUNCTION sensor_measure_history_sync();
