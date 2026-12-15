-- release_run.dev: the run targets the dev firmware channel; read by Retry
-- even when the run failed before resolved_plan was stored.
ALTER TABLE release_run ADD COLUMN dev BOOLEAN NOT NULL DEFAULT FALSE;
