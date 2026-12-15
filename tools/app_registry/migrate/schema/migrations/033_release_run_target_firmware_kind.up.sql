-- release_run_target / app_build_log: accept 'firmware' (and 'binary' for the
-- build log) alongside image/chart so firmware releases can be recorded.
ALTER TABLE release_run_target DROP CONSTRAINT release_run_target_kind_check;
ALTER TABLE release_run_target ADD CONSTRAINT release_run_target_kind_check
    CHECK (kind IN ('image', 'chart', 'firmware'));

ALTER TABLE app_build_log DROP CONSTRAINT app_build_log_kind_check;
ALTER TABLE app_build_log ADD CONSTRAINT app_build_log_kind_check
    CHECK (kind IN ('image', 'chart', 'binary', 'firmware'));
