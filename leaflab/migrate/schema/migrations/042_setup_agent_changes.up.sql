-- Migration 042: per-user switch allowing the setup agent to change this
-- user's LeafLab configuration. Off by default for existing and new users.

ALTER TABLE leaflab_user
    ADD COLUMN setup_agent_changes_enabled BOOLEAN NOT NULL DEFAULT FALSE;
