-- Rollback awaiting_approval; rows in that state revert to building.
UPDATE release_run_target SET state = 'building' WHERE state = 'awaiting_approval';
ALTER TABLE release_run_target DROP CONSTRAINT release_run_target_state_check;
ALTER TABLE release_run_target ADD CONSTRAINT release_run_target_state_check CHECK (
    state IN ('queued', 'building', 'built', 'pushed', 'publishing', 'recording', 'succeeded', 'failed')
);
