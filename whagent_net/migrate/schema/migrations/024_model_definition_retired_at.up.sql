-- Soft delete: a retired model definition stays readable by id for existing
-- sessions and history, but cannot be chosen for new agent writes.
ALTER TABLE model_definition ADD COLUMN retired_at TIMESTAMPTZ NULL;
