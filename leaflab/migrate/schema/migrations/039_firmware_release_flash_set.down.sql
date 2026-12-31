DROP TRIGGER firmware_release_flash_part_guard ON firmware_release_flash_part;
DROP FUNCTION firmware_release_flash_part_guard();
DROP TABLE firmware_release_flash_part;
ALTER TABLE firmware_release DROP CONSTRAINT firmware_release_flash_set_identity;
ALTER TABLE firmware_release DROP COLUMN flash_size;
ALTER TABLE firmware_release DROP COLUMN chip;
