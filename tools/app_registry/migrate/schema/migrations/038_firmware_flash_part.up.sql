-- App Registry -- complete USB flash set for a firmware release (requirement
-- 336cd425). A record with no flash set keeps chip/flash_size empty and has no
-- firmware_flash_part rows; it stays usable over the air only.
--
-- Children of firmware_provenance and immutable like it: there is no update
-- path, a re-record either matches every part and is a no-op or is refused.

ALTER TABLE firmware_provenance ADD COLUMN chip TEXT NOT NULL DEFAULT '';
ALTER TABLE firmware_provenance ADD COLUMN flash_size TEXT NOT NULL DEFAULT '';

CREATE TABLE firmware_flash_part (
    firmware_flash_part_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    firmware_provenance_id  UUID NOT NULL REFERENCES firmware_provenance (firmware_provenance_id),
    name                    TEXT NOT NULL,
    part_offset             BIGINT NOT NULL CHECK (part_offset >= 0),
    size                    BIGINT NOT NULL CHECK (size > 0),
    sha256                  TEXT NOT NULL,
    storage_key             TEXT NOT NULL,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT firmware_flash_part_name_unique UNIQUE (firmware_provenance_id, name)
);

CREATE INDEX firmware_flash_part_provenance_idx ON firmware_flash_part (firmware_provenance_id);
