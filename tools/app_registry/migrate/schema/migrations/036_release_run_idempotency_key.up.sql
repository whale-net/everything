-- release_run.idempotency_key: optional caller-supplied key for TriggerRelease.
-- A retry with the same key returns the original run instead of starting a new
-- one. NULL for keyless triggers (UI, CLI), which the partial index ignores.
ALTER TABLE release_run ADD COLUMN idempotency_key TEXT;

CREATE UNIQUE INDEX release_run_idempotency_key_uniq
    ON release_run (idempotency_key)
    WHERE idempotency_key IS NOT NULL;
