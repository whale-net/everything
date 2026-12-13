-- Reverts 050. Lossless like 037's down: soft-deleted patches and volumes
-- are kept (deleted_at is dropped, so they become live) rather than
-- hard-deleted. Version history and the action overlay are dropped.

DROP TABLE IF EXISTS game_config_action_overlays;

ALTER TABLE configuration_patches
    DROP CONSTRAINT configuration_patches_volume_id_fkey;
ALTER TABLE configuration_patches
    ADD CONSTRAINT configuration_patches_volume_id_fkey
    FOREIGN KEY (volume_id) REFERENCES game_config_volumes(volume_id) ON DELETE SET NULL;

ALTER TABLE configuration_patches
    DROP CONSTRAINT configuration_patches_strategy_id_fkey;
ALTER TABLE configuration_patches
    ADD CONSTRAINT configuration_patches_strategy_id_fkey
    FOREIGN KEY (strategy_id) REFERENCES configuration_strategies(strategy_id) ON DELETE CASCADE;

DROP INDEX IF EXISTS idx_game_config_volumes_live_config;
DROP INDEX IF EXISTS idx_config_patches_live_scope;

ALTER TABLE game_config_volumes DROP COLUMN deleted_at;
ALTER TABLE configuration_patches DROP COLUMN deleted_at;

DROP TABLE IF EXISTS action_scope_versions;
DROP TABLE IF EXISTS game_config_volume_scope_versions;
DROP TABLE IF EXISTS configuration_patch_scope_versions;
