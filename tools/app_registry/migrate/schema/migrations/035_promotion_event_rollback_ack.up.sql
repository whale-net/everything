-- promotion_event: record an explicit anti-rollback acknowledgement and who
-- gave it (firmware prod promotions below the highest previously-promoted build).
ALTER TABLE promotion_event
    ADD COLUMN IF NOT EXISTS acknowledge_anti_rollback BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS acknowledged_by TEXT NOT NULL DEFAULT '';

-- Backs the prod ratchet query's history walk over a target key.
CREATE INDEX IF NOT EXISTS promotion_target_key_idx ON promotion (target_key, environment_id);
