DROP INDEX IF EXISTS release_run_idempotency_key_uniq;
ALTER TABLE release_run DROP COLUMN idempotency_key;
