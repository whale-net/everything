-- Migration 051: label and disabled flag on configuration patches, so the
-- patch editor can round-trip them. Disabled patches are kept but skipped
-- when rendering.

ALTER TABLE configuration_patches
    ADD COLUMN label TEXT,
    ADD COLUMN disabled BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN configuration_patches.label IS 'Optional user-facing name of the patch in the patch editor';
COMMENT ON COLUMN configuration_patches.disabled IS 'TRUE = patch is kept but skipped when rendering';
