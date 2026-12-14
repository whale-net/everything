-- Reverts 051. Disabled patches become enabled; labels are dropped.

ALTER TABLE configuration_patches
    DROP COLUMN disabled,
    DROP COLUMN label;
