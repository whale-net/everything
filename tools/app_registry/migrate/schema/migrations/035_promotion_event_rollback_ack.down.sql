DROP INDEX IF EXISTS promotion_target_key_idx;
ALTER TABLE promotion_event
    DROP COLUMN IF EXISTS acknowledged_by,
    DROP COLUMN IF EXISTS acknowledge_anti_rollback;
