-- Migration 050: save safety for the patch, volume and action list editors.
--
-- 1. Append-only scope version rows (not SCD2: a scope is a list, not one
--    entity). The current version of a scope is MAX(version); a save inserts
--    version = expected + 1, so a PK collision means a stale save (conflict).
--    A scope with no rows is at version 0.
-- 2. Soft delete (deleted_at) on configuration_patches and
--    game_config_volumes, following action_definitions (037). Reads filter
--    deleted_at IS NULL.
-- 3. FKs that silently dropped or stranded patches become NO ACTION.
-- 4. Config-level overlay of inherited game actions (hide + display order).

-- 1. Scope version rows ------------------------------------------------------

-- Scope: all patches of one strategy (file) at one level for one entity.
CREATE TABLE configuration_patch_scope_versions (
    strategy_id BIGINT       NOT NULL REFERENCES configuration_strategies(strategy_id),
    patch_level VARCHAR(50)  NOT NULL CHECK (patch_level IN ('game_config', 'server_game_config', 'session')),
    entity_id   BIGINT       NOT NULL,
    version     BIGINT       NOT NULL CHECK (version > 0),
    saved_by    TEXT         NOT NULL,
    saved_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    snapshot    JSONB        NOT NULL,
    reason      TEXT,
    PRIMARY KEY (strategy_id, patch_level, entity_id, version)
);

COMMENT ON TABLE configuration_patch_scope_versions IS 'Append-only whole-list snapshots of a patch scope (strategy x level x entity); current version = MAX(version), version 0 = no rows';

-- Scope: all volumes of one game config.
CREATE TABLE game_config_volume_scope_versions (
    game_config_id BIGINT      NOT NULL REFERENCES game_configs(config_id) ON DELETE CASCADE,
    version        BIGINT      NOT NULL CHECK (version > 0),
    saved_by       TEXT        NOT NULL,
    saved_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    snapshot       JSONB       NOT NULL,
    reason         TEXT,
    PRIMARY KEY (game_config_id, version)
);

COMMENT ON TABLE game_config_volume_scope_versions IS 'Append-only whole-list snapshots of a config''s volumes; current version = MAX(version), version 0 = no rows';

-- Scope: the action list of one owner (a game, or a config incl. its overlay).
CREATE TABLE action_scope_versions (
    definition_level VARCHAR(50) NOT NULL CHECK (definition_level IN ('game', 'game_config')),
    entity_id        BIGINT      NOT NULL,
    version          BIGINT      NOT NULL CHECK (version > 0),
    saved_by         TEXT        NOT NULL,
    saved_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    snapshot         JSONB       NOT NULL,
    reason           TEXT,
    PRIMARY KEY (definition_level, entity_id, version)
);

COMMENT ON TABLE action_scope_versions IS 'Append-only whole-list snapshots of an action owner''s list (game, or config with its overlay); current version = MAX(version), version 0 = no rows';

-- 2. Soft delete -------------------------------------------------------------

ALTER TABLE configuration_patches
    ADD COLUMN deleted_at TIMESTAMPTZ;

COMMENT ON COLUMN configuration_patches.deleted_at IS 'Soft-delete marker: NULL = live patch; non-NULL = deleted, excluded from rendering and editors';

-- UNIQUE (config_id, name) deliberately stays full (covers deleted rows):
-- creating a volume with a deleted volume's name reattaches that row and its
-- data location by clearing deleted_at, rather than inserting a new row.
ALTER TABLE game_config_volumes
    ADD COLUMN deleted_at TIMESTAMPTZ;

COMMENT ON COLUMN game_config_volumes.deleted_at IS 'Soft-delete marker: NULL = live volume; non-NULL = deleted, row kept so re-creating the same name reattaches its data';

CREATE INDEX idx_config_patches_live_scope
    ON configuration_patches (strategy_id, patch_level, entity_id, patch_order)
    WHERE deleted_at IS NULL;

CREATE INDEX idx_game_config_volumes_live_config
    ON game_config_volumes (config_id)
    WHERE deleted_at IS NULL;

-- 3. FKs that dropped or stranded patches ------------------------------------

ALTER TABLE configuration_patches
    DROP CONSTRAINT configuration_patches_strategy_id_fkey;
ALTER TABLE configuration_patches
    ADD CONSTRAINT configuration_patches_strategy_id_fkey
    FOREIGN KEY (strategy_id) REFERENCES configuration_strategies(strategy_id);

ALTER TABLE configuration_patches
    DROP CONSTRAINT configuration_patches_volume_id_fkey;
ALTER TABLE configuration_patches
    ADD CONSTRAINT configuration_patches_volume_id_fkey
    FOREIGN KEY (volume_id) REFERENCES game_config_volumes(volume_id);

-- 4. Config-level overlay of inherited game actions --------------------------

-- One row per (config, inherited game action) the config hides or reorders.
-- Config overrides stay action_definitions rows at definition_level
-- 'game_config' with the game action's name.
CREATE TABLE game_config_action_overlays (
    config_id     BIGINT      NOT NULL REFERENCES game_configs(config_id) ON DELETE CASCADE,
    action_id     BIGINT      NOT NULL REFERENCES action_definitions(action_id),
    hidden        BOOLEAN     NOT NULL DEFAULT FALSE,
    display_order INT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (config_id, action_id)
);

CREATE INDEX idx_game_config_action_overlays_action_id
    ON game_config_action_overlays (action_id);

COMMENT ON TABLE game_config_action_overlays IS 'Config-level hide flag and display order for inherited game-level actions; display_order NULL = keep the game action''s own order';
