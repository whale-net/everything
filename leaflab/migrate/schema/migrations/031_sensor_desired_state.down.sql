DROP INDEX IF EXISTS sensor_board_id_name_key;
-- Suffix displaced names so the full unique constraint can be restored.
UPDATE sensor SET name = left(name, 40) || '#' || sensor_id WHERE NOT holds_name;
ALTER TABLE sensor ADD CONSTRAINT sensor_board_id_name_key UNIQUE (board_id, name);
ALTER TABLE sensor DROP COLUMN holds_name;
DROP TABLE IF EXISTS sensor_retirement_history;
DROP TABLE IF EXISTS sensor_desired_change;
