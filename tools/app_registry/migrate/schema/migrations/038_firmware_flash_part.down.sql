DROP TABLE IF EXISTS firmware_flash_part;

ALTER TABLE firmware_provenance DROP COLUMN IF EXISTS flash_size;
ALTER TABLE firmware_provenance DROP COLUMN IF EXISTS chip;
