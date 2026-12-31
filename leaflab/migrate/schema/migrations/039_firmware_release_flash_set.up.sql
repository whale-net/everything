-- Migration 039: the USB flash set imported with a production firmware release.
-- A release with no flash set keeps chip/flash_size empty and has no
-- firmware_release_flash_part rows; it stays usable over the air only.
-- Already-imported releases are not backfilled.

ALTER TABLE firmware_release ADD COLUMN chip TEXT NOT NULL DEFAULT '';
ALTER TABLE firmware_release ADD COLUMN flash_size TEXT NOT NULL DEFAULT '';
ALTER TABLE firmware_release ADD CONSTRAINT firmware_release_flash_set_identity
    CHECK ((chip = '') = (flash_size = ''));

CREATE TABLE firmware_release_flash_part (
    firmware_release_flash_part_id BIGSERIAL PRIMARY KEY,
    firmware_release_id BIGINT NOT NULL REFERENCES firmware_release(firmware_release_id),
    name                TEXT   NOT NULL CHECK (name IN ('bootloader', 'partitions', 'otadata', 'app')),
    part_offset         BIGINT NOT NULL CHECK (part_offset >= 0),
    size                BIGINT NOT NULL CHECK (size > 0),
    sha256              TEXT   NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    object_key          TEXT   NOT NULL CHECK (object_key <> '' AND position('://' IN object_key) = 0),
    CONSTRAINT firmware_release_flash_part_name_unique UNIQUE (firmware_release_id, name)
);
CREATE INDEX idx_firmware_release_flash_part_release
    ON firmware_release_flash_part(firmware_release_id);

-- Flash-set parts are immutable: there is no update path and deleting one
-- would silently turn a release into an OTA-only one.
CREATE FUNCTION firmware_release_flash_part_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'firmware_release_flash_part rows are immutable'
        USING ERRCODE = 'restrict_violation';
END;
$$;
CREATE TRIGGER firmware_release_flash_part_guard
    BEFORE UPDATE OR DELETE ON firmware_release_flash_part
    FOR EACH ROW EXECUTE FUNCTION firmware_release_flash_part_guard();
