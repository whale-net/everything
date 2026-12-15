-- Rollback: firmware/binary rows cannot satisfy the narrower CHECKs, so delete them.
DELETE FROM release_run_target WHERE kind = 'firmware';
ALTER TABLE release_run_target DROP CONSTRAINT release_run_target_kind_check;
ALTER TABLE release_run_target ADD CONSTRAINT release_run_target_kind_check
    CHECK (kind IN ('image', 'chart'));

DELETE FROM app_build_log WHERE kind IN ('binary', 'firmware');
ALTER TABLE app_build_log DROP CONSTRAINT app_build_log_kind_check;
ALTER TABLE app_build_log ADD CONSTRAINT app_build_log_kind_check
    CHECK (kind IN ('image', 'chart'));
