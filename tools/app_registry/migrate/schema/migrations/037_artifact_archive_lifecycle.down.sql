-- Roll back artifact archive lifecycle, preservation, and archive plan/run
-- storage (migration 037).
DROP TABLE IF EXISTS archive_run_item;
DROP TABLE IF EXISTS archive_run;
DROP TABLE IF EXISTS archive_candidate;
DROP TABLE IF EXISTS archive_plan;
DROP TABLE IF EXISTS artifact_preservation_event;
DROP TABLE IF EXISTS artifact_preservation;

-- Archived was a published artifact before archival; pre-037 only knows
-- published, so restore that state instead of dropping the row.
UPDATE artifact SET state = 'published' WHERE state = 'archived';

ALTER TABLE artifact DROP CONSTRAINT artifact_state_shape;
ALTER TABLE artifact DROP COLUMN IF EXISTS archive_fail_reason;
ALTER TABLE artifact DROP COLUMN IF EXISTS archived_at;

ALTER TABLE artifact ADD CONSTRAINT artifact_state_shape CHECK (
    (state = 'allocated'  AND digest IS NULL     AND build_id IS NULL) OR
    (state = 'publishing' AND digest IS NULL     AND build_id IS NOT NULL) OR
    (state = 'published'  AND digest IS NOT NULL AND build_id IS NOT NULL) OR
    (state = 'failed'     AND digest IS NULL)
);

ALTER TABLE artifact DROP CONSTRAINT artifact_state_check;
ALTER TABLE artifact ADD CONSTRAINT artifact_state_check
    CHECK (state IN ('allocated', 'publishing', 'published', 'failed'));
