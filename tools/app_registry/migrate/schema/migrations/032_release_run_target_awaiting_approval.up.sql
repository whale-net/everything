-- release_run_target: add awaiting_approval (firmware sign job waiting on its
-- Environment approval; returns to building on approval, or failed).
ALTER TABLE release_run_target DROP CONSTRAINT release_run_target_state_check;
ALTER TABLE release_run_target ADD CONSTRAINT release_run_target_state_check CHECK (
    state IN ('queued', 'building', 'awaiting_approval', 'built', 'pushed', 'publishing', 'recording', 'succeeded', 'failed')
);
