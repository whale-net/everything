# Save safety for manmanv2 editors

Implementation spec for every editor in the SPA wireframes. The reference UI is
`screens/24-config-patches.html` (editor), `25-config-patches-conflict.html`
(merge), and `27-config-patches-history.html` (history). Every other editor
reuses that markup.

## The save model

1. **Draft.** Edits stay in a client-side draft for the editor's scope. Nothing
   is written until Save.
2. **Unsaved bar, only when dirty.** It shows the change count, Discard, and
   Save (`btn-sm btn-success`). There is no Save button at rest.
3. **Leave prompt.** Navigating away, switching scope (another file, host, or
   volume) or restoring history with a dirty draft asks first.
4. **Version check.** The editor loads a `version` and sends it back on save.
   A mismatch returns a conflict, writes nothing, and opens the merge screen
   (25). Patches touched on only one side carry over. Patches touched on both
   sides, or deleted on one side, need a choice. Save merged is one new
   atomic save against the latest version.
5. **Validation blocks save.** If the result would not parse, or breaks a rule
   (port outside an allowed range, overlapping mount paths), Save is disabled
   and the draft stays as typed. Warnings (an unknown key) allow Save.
6. **Failed save keeps the draft.** On a network or server error, show an
   error alert with Retry. Nothing is partly written.
7. **Atomic per scope.** One save is one transaction and one new version.
8. **History.** Every save, delete, merge and restore is a version. Restore
   writes a new version and never rewrites history.
9. **Soft delete.** Delete writes a version with the item removed. It can be
   restored from History. Volume data is never deleted by a config edit.

## Editors and their atomic scope

| Editor | Screen | Atomic scope (one version) |
|---|---|---|
| Config file patches | 24 | One strategy (file) × one level × one entity: all its patches, order, disabled flags, labels, `volume_id`, `path_override` |
| Deployment patches | 26 | Same, at `server_game_config` level for one deployment |
| Config page | 20 | `game_configs` row: name, image, args, entrypoint, ports, environment |
| Actions editor | 21 | One config's (or game's) action list: order, overrides, hides, own actions with their input fields and options |
| Volumes editor | 22 | All `game_config_volumes` of one config, plus their backup schedules and pre-backup action order |
| Deployment settings | 31 | One `server_game_configs` row: port bindings and env overrides |
| Game page | 15 | `games` row plus default environment |
| Servers network form | 50 | One server's public address and `server_allowed_port_ranges` |
| Volume file text edit | 23 | One file on the host. Its version is the content hash. Writes go to a temp file, then rename. |

## Backend pieces

- **Version per editable aggregate.** Add `version BIGINT NOT NULL DEFAULT 1`
  to `games`, `game_configs`, `server_game_configs`, and `servers`. Child-list
  scopes (patches per file, volumes per config, actions per owner) use a
  version row keyed by the scope. Every write does
  `UPDATE … SET version = version + 1 WHERE id = $1 AND version = $2`, and
  zero rows updated means a conflict. Expose the version as an ETag or a
  `version` field on read and update RPCs.
- **Conflict response.** gRPC `FAILED_PRECONDITION` (HTTP 409) with the
  current version, who saved it, when, and the current content, so the client
  can build the merge without a second read.
- **Atomic list save.** Replace per-row Create/Update/Delete RPCs with one
  `Save<Scope>` RPC that takes the full list and `expected_version`, and diffs
  inside one transaction. Applies to patches, volumes, and actions.
- **History for patch, volume and action scopes: append-only version rows.**
  `<scope>_versions(scope_key, version, saved_by, saved_at, snapshot JSONB,
  reason)`. A scope is a list, so a whole-list snapshot per version is what
  restore and the 27 diff need. SCD2 does not fit: there is no single entity
  whose value changes. Derive a "valid at T" view with
  `LEAD(saved_at) OVER (PARTITION BY scope_key ORDER BY version)` if needed.
- **History for row aggregates (game, config, deployment, server network):
  SCD2.** `<table>_history` with `valid_from`/`valid_to`, close-and-open in the
  same transaction as the version bump, and a partial index
  `WHERE valid_to IS NULL`. See `.claude/skills/architecture-scd2/SKILL.md`.
- **Soft delete.** Add `deleted_at TIMESTAMPTZ` to `games`, `game_configs`,
  `server_game_configs`, `configuration_patches`, and `game_config_volumes`,
  following `action_definitions` (migration 037) and backups (030). Reads
  filter `deleted_at IS NULL`. Replace `ON DELETE CASCADE` from strategies to
  patches and `ON DELETE SET NULL` on `configuration_patches.volume_id`,
  because both silently drop or strand data. Restore clears `deleted_at` and
  writes a version.
- **Volume identity guard.** A rename or Bind/Named switch is rejected unless
  the request carries an explicit `data_choice` (`move` or `start_empty`). The
  old location is recorded so it shows under Servers › Data left on this host.
- **Host file API (23).** Read returns a content hash. Write takes
  `expected_hash`, writes to a temp file, then renames. Delete moves the file
  to a per-volume trash.

## Known bugs to fix first

1. Two JSON/YAML patches on one file are joined with a newline into
   unparseable input. Apply each patch in turn.
2. `volume_id`/`path_override` can't be set on create, and the renderer
   ignores them.
3. Files reach the server only through bind volumes. Named volumes never get
   them.
4. `session` patches are never applied.
5. The read-only volume option is sent as a JSON bool, but the host expects a
   string map. The host never mounts `:ro`.
6. `UpdateGameConfigVolume` from the UI drops `volume_type`.
7. The config-strategy docs stub (`pages/config_strategies_docs.templ`, since retired) said patches aren't built.
8. `manmanv2/ARCHITECTURE.md` marks restore as done, but no restore exists.

## Test plan: no data loss

Migration tests follow AGENTS.md § Migration Tests: derive the head with
`runner.LatestVersion()`, use `runner.Migrate(N)` rather than `Steps`, and
never assert a literal schema version. "New" means the target doesn't exist
yet; the rest were verified with `bazel query 'tests(//manmanv2/...)'`.

| # | Case | Proves | Target |
|---|---|---|---|
| 1 | Concurrent save | Two saves from version N: the first wins, the second gets a conflict with the current content, and the first's rows are unchanged | `//manmanv2/api/repository/postgres:configuration_patch_integration_test`, `:gameconfig_integration_test`, `:gameconfigvolume_integration_test`, `:servergameconfig_integration_test`, `:action_integration_test`; `//manmanv2/api/handlers:handlers_test` (409 mapping) |
| 2 | Failed save keeps the draft | A repository error mid-save rolls back the transaction, leaves the version unchanged, and the handler returns a retryable error. The UI re-renders the draft with Retry. | `//manmanv2/api/handlers:handlers_test`; `//manmanv2/ui:ui_test` |
| 3 | Validation blocks save | Unparseable JSON/YAML, an out-of-range port, or overlapping mount paths are rejected before any write, and the version is unchanged | `//manmanv2/api/handlers:handlers_test`; `//manmanv2/host/config:config_test` (parse checks) |
| 4 | Round-trip fidelity | Save then load keeps patch order, disabled flags, labels, leading and trailing whitespace in `patch_content`, `path_override`, and `volume_id`. The renderer honours `path_override` and `volume_id`. | `//manmanv2/api/repository/postgres:configuration_patch_integration_test`; `//manmanv2/host/config:config_test` |
| 5 | No-op save is byte-identical | Saving an unchanged draft writes no new version, and rendered files are byte-identical across two renders | `:configuration_patch_integration_test`; `//manmanv2/host/config:config_test` |
| 6 | Delete is soft and restorable | Deleting a patch, volume, config or game sets `deleted_at`, hides it from reads, keeps its rows, and Restore brings it back as a new version | `:action_soft_delete_integration_test` (existing pattern); new `//manmanv2/api/repository/postgres:soft_delete_restore_integration_test` |
| 7 | Dirty-navigation prompt | Editor pages render the leave guard and the unsaved bar only when dirty | `//manmanv2/ui/pages:pages_test`; browser check new `//manmanv2/ui:editor_e2e_test` |
| 8 | Volume identity change | A rename or type change without `data_choice` is rejected. With `start_empty`, the old location is listed as orphaned. Patches keep their `volume_id`. | `:gameconfigvolume_integration_test`; `//manmanv2/api/handlers:handlers_test` |
| 9 | Action reorder round-trip | Reordering, hiding, and overriding actions, then saving and loading, returns the same order and flags. Pre-backup order is unchanged. | `:action_integration_test`, `:backup_config_actions_integration_test` |
| 10 | Version and history migrations | The new columns and tables migrate up and down on a seeded database without losing rows | new `//manmanv2/migrate:save_safety_migration_integration_test` |

`:` targets are under `//manmanv2/api/repository/postgres`. Run them all with
`bazel test //manmanv2/...`; the integration tests need the test database
(`Test Database Integration` CI job).
