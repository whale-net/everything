# manmanv2 UI Route Inventory

Every HTTP route the manmanv2 UI serves, and where it lives in the M10
single-page workspace (`design/wireframes-spa/screens/`). Later M10 page
tasks and the legacy-retirement task are graded against this list: no route
may lose its home without an explicit retirement row.

`routes_audit_test.go` fails if a pattern registered via `mux.HandleFunc` in
this package has no row here. Patterns are matched by their exact text in
backticks in the first column.

Columns:

- **Pattern** -- the registered `ServeMux` pattern, or a sub-route
  dispatched inside a prefix handler (indented under its parent).
- **Method(s)** -- HTTP methods the handler accepts.
- **Handler** -- the Go func that serves it.
- **Operation** -- what it does for the user.
- **Kind** -- page | fragment | mutation | SSE | redirect | auth/infra.
- **M10 home** -- the M10 surface that reaches it, with the screen file;
  or `retired -> redirect to X`; or `internal fragment kept`.

## Top-level registrations

| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/favicon.ico` | GET | `FaviconHandler` | Static favicon | auth/infra | internal fragment kept (served by htmxbase shell) |
| `/health` | GET | `handleHealth` | Liveness probe JSON | auth/infra | internal fragment kept (k8s probe; no UI surface) |
| `/auth/login` | GET | `auth.HandleLogin` | OIDC sign-in redirect; also MCP OAuth sign-in URL | auth/infra | internal fragment kept (top bar sign-in) |
| `/auth/callback` | GET | `auth.HandleCallback` | OIDC callback | auth/infra | internal fragment kept |
| `/auth/logout` | GET | `auth.HandleLogout` | Sign out | auth/infra | internal fragment kept (top bar user menu) |
| `/select-server` | POST | `handleSelectServer` | Set selected_server_id cookie and return to referer | mutation | retired -> redirect to Referer; M10 has no global server selector (Servers list/quick look, [50-servers](design/wireframes-spa/screens/50-servers.html)) |
| `/` | GET | `handleRootRedirect` | Redirect to the Games tree (was Dashboard home) | redirect | retired -> redirect to /games (Games tree, [10-fleet](design/wireframes-spa/screens/10-fleet.html)) |
| `/sessions` | GET | `handleSessionsRedirect` | Legacy sessions list | redirect | retired -> redirect to /activity ([40-activity](design/wireframes-spa/screens/40-activity.html)) |
| `/sessions/` | GET, POST | `handleSessionDetail` | Session detail page and its sub-routes (see below) | page | Session page, [41-session](design/wireframes-spa/screens/41-session.html) |
| `/sessions/deployments/` | POST | `handleDeploymentAction` | Deployment row start/stop/restart (see below) | mutation | Games tree row actions and quick look, [10-fleet](design/wireframes-spa/screens/10-fleet.html), [12-fleet-paired](design/wireframes-spa/screens/12-fleet-paired.html); Deployment page header, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |
| `/sessions/start` | POST | `handleSessionStart` | Start a session for a deployment | mutation | Deployment page header Start, [30-deployment](design/wireframes-spa/screens/30-deployment.html); tree row Start, [10-fleet](design/wireframes-spa/screens/10-fleet.html) |
| `/api/sessions/check-active` | GET | `handleCheckActiveSession` | Has the deployment a live session (start guard) | fragment | internal fragment kept (start-button guard on tree row / Deployment page) |
| `/api/sessions/historical-logs` | GET | `handleHistoricalLogs` | Historical log lines for a session | fragment | Session page logs, [41-session](design/wireframes-spa/screens/41-session.html) |
| `/api/sessions/` | POST | `handleSessionStdin` | `/api/sessions/{id}/stdin`: send console input to a live session | mutation | Deployment page console/actions, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |
| `/api/deployments/` | GET | `handleDeploymentRowFragment` | `/api/deployments/{sgc_id}/row`: one deployment row (self-poll, post-action swap) | fragment | internal fragment kept (Games tree deployment row, [10-fleet](design/wireframes-spa/screens/10-fleet.html)) |
| `/api/live/deployments` | GET | `handleDeploymentsLiveSSE` | Per-deployment live row status stream | SSE | internal fragment kept (Games tree live badges, [10-fleet](design/wireframes-spa/screens/10-fleet.html)) |
| `/activity` | GET | `handleActivity` | Fleet Live now / History | page | Activity, [40-activity](design/wireframes-spa/screens/40-activity.html) |
| `/api/live/activity` | GET | `handleActivityLiveSSE` | Fleet-wide live status stream | SSE | internal fragment kept (Activity live list, [40-activity](design/wireframes-spa/screens/40-activity.html)) |
| `/games` | GET | `handleGamesTree` | Games tree; `filter=running\|attention` narrows it (the top-bar counts link here), `sel=game:N\|config:N\|deployment:N` selects the quick look, `pane=1` returns only the pane, `live=1` returns the rows' out-of-band status refresh the tree polls | page | Games tree, [10-fleet](design/wireframes-spa/screens/10-fleet.html) (empty state [13-fleet-none](design/wireframes-spa/screens/13-fleet-none.html)) |
| `/games/new` | GET | `handleGameNew` | New-game form | fragment | Games tree header "Add game", [10-fleet](design/wireframes-spa/screens/10-fleet.html) |
| `/games/create` | POST | `handleGameCreate` | Create game | mutation | Games tree header "Add game", [10-fleet](design/wireframes-spa/screens/10-fleet.html) |
| `/games/` | GET, POST, DELETE | `handleGameDetail` | Game detail page and game/config sub-routes (see below) | page | Game page, [15-game](design/wireframes-spa/screens/15-game.html); quick look [14-fleet-game](design/wireframes-spa/screens/14-fleet-game.html) |
| `/docs/config-strategies` | GET | `handleConfigStrategiesDocs` | Config strategy reference docs | page | Patch editor help link, [24-config-patches](design/wireframes-spa/screens/24-config-patches.html) |
| `/servers` | GET | `handleServers` | Servers page: hosts with status badges | page | Servers, [50-servers](design/wireframes-spa/screens/50-servers.html) |
| `/servers/` | GET | `handleServers` | `/servers/{id}`: Servers page with that host's manage pane; deeper paths redirect to it | page | Servers manage pane, [50-servers](design/wireframes-spa/screens/50-servers.html) |
| `/infrastructure` | GET | `handleInfrastructure` | Legacy hosts list | redirect | retired -> redirect to /servers (or /servers/{id} for ?manage={id}) |
| `/infrastructure/` | GET, POST | `handleInfrastructureAction` | Host drain/undrain/address/port ranges (see below) | mutation | Servers quick look, [50-servers](design/wireframes-spa/screens/50-servers.html) |
| `/workshop` | GET | `handleWorkshopPage` | Workshop page (Libraries, Installs, Host cache tabs via ?tab=; Installs takes `game_id` and `deployment_id`, linked from the deployment rail's Mods row) | page | Workshop, [70-workshop](design/wireframes-spa/screens/70-workshop.html), [71-workshop-installs](design/wireframes-spa/screens/71-workshop-installs.html) |
| `/workshop/library` | GET | `handleWorkshopLibraryRedirect` | Legacy library page | redirect | retired -> redirect to /workshop ([70-workshop](design/wireframes-spa/screens/70-workshop.html)) |
| `/workshop/search` | GET | `handleWorkshopSearch` | Search the game's addons to add to a library | fragment | Workshop Libraries tab, Add addons > Search, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/addon` | GET | `handleWorkshopAddonDetail` | Addon page: details, libraries, collection items | page | Workshop addon page (workspace shell), opened from a library's addon row, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/library-detail` | GET | `handleLibraryDetail` | Legacy library page | redirect | retired -> redirect to /workshop?library_id=N ([70-workshop](design/wireframes-spa/screens/70-workshop.html)) |
| `/workshop/create-library` | POST | `handleCreateLibrary` | Create library | mutation | Workshop Libraries tab New library, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/delete-library` | POST | `handleDeleteLibrary` | Delete library | mutation | Workshop Libraries tab library pane, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/add-addon-to-library` | POST | `handleAddAddonToLibrary` | Add addon to library | mutation | Workshop Libraries tab Add addons > Search; Workshop addon page, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/remove-addon-from-library` | POST | `handleRemoveAddonFromLibrary` | Remove addon from library | mutation | Workshop Libraries tab library pane; Workshop addon page, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/add-library-reference` | POST | `handleAddLibraryReference` | Nest a library in another | mutation | Workshop Libraries tab library pane, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/remove-library-reference` | POST | `handleRemoveLibraryReference` | Un-nest a library | mutation | Workshop Libraries tab library pane, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/installations` | GET | `handleWorkshopInstallations` | Legacy per-config installations page | redirect | retired -> redirect to /workshop?tab=installs&deployment_id=N ([71-workshop-installs](design/wireframes-spa/screens/71-workshop-installs.html)) |
| `/workshop/install` | POST | `handleInstallAddon` | Install addon directly on a deployment | mutation | Workshop Installs tab deployment card, [71-workshop-installs](design/wireframes-spa/screens/71-workshop-installs.html) |
| `/workshop/remove` | POST | `handleRemoveInstallation` | Remove an installation | mutation | Workshop Installs tab, [71-workshop-installs](design/wireframes-spa/screens/71-workshop-installs.html) |
| `/workshop/reset` | POST | `handleResetInstallation` | Retry a failed installation; with `all_failed=1` and `game_id`, retry every failed install of the game | mutation | Workshop Installs tab row Retry and Retry all failed, [71-workshop-installs](design/wireframes-spa/screens/71-workshop-installs.html) |
| `/workshop/fetch-metadata` | POST | `handleFetchAddonMetadata` | Fetch addon metadata from Steam | mutation | retired (no control; Add addons > Paste IDs on the Libraries tab replaces it, [70-workshop](design/wireframes-spa/screens/70-workshop.html)) |
| `/workshop/create-addon` | POST | `handleCreateAddon` | Create addon | mutation | retired (no control; Add addons > Paste IDs on the Libraries tab replaces it, [70-workshop](design/wireframes-spa/screens/70-workshop.html)) |
| `/workshop/update-addon-details` | POST | `handleUpdateAddonDetails` | Edit addon details | mutation | Workshop addon page, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/update-library` | POST | `handleUpdateLibrary` | Edit library | mutation | Workshop Libraries tab library pane Rename, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/delete-addon` | POST | `handleDeleteAddon` | Delete addon | mutation | Workshop addon page, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/api/available-addons` | GET | `handleAvailableAddons` | Addon picker options | fragment | retired (no caller; the Libraries tab Search lists addons via /workshop/search) |
| `/workshop/api/available-libraries` | GET | `handleAvailableLibraries` | Library picker options | fragment | retired (no caller; the library pane's Include a library menu is server-rendered) |
| `/workshop/api/presets-for-game` | GET | `handlePresetsForGame` | Path presets for a game | fragment | retired (no caller; Add addons renders the game's presets server-side) |
| `/workshop/batch-status` | GET | `handleWorkshopBatchStatus` | Collection / pasted-ID import results | page | Workshop import results (workspace shell), linked from Add addons, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/cache` | GET | `handleWorkshopCache` | A cache row's verify poll (`cache_entry_id`); otherwise redirects to the Host cache tab | fragment | Workshop Host cache tab row, [72-workshop-cache](design/wireframes-spa/screens/72-workshop-cache.html) |
| `/workshop/cache-blade` | GET | `handleWorkshopCacheBlade` | Redirect to the Host cache tab | redirect | retired (Workshop Host cache tab, [72-workshop-cache](design/wireframes-spa/screens/72-workshop-cache.html)) |
| `/workshop/cache/verify` | POST | `handleWorkshopCacheVerify` | Verify a cache entry; the row shows Verifying and polls for the result | mutation | Workshop Host cache tab row, [72-workshop-cache](design/wireframes-spa/screens/72-workshop-cache.html) |
| `/workshop/cache/evict` | POST | `handleWorkshopCacheEvict` | Evict a cache entry (confirmed); the row is removed in place | mutation | Workshop Host cache tab row, [72-workshop-cache](design/wireframes-spa/screens/72-workshop-cache.html) |
| `/workshop/bulk-add-collection` | POST | `handleBulkAddCollection` | Import a Steam collection | mutation | Workshop Libraries tab Add addons > Collection, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/batch-create-addons` | POST | `handleBatchCreateAddons` | Create many addons at once | mutation | Workshop Libraries tab Add addons > Paste IDs, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/workshop/conflicts` | GET | `handleWorkshopLibraryConflicts` | SGC->config library migration conflicts | page | Workshop conflicts page (workspace shell), linked from the Libraries tab banner, [70-workshop](design/wireframes-spa/screens/70-workshop.html); Config page libraries, [20-config](design/wireframes-spa/screens/20-config.html) |
| `/workshop/conflicts/resolve` | POST | `handleResolveLibraryMigrationConflict` | Resolve a migration conflict | mutation | Workshop conflicts page, [70-workshop](design/wireframes-spa/screens/70-workshop.html) |
| `/backups` | GET | `handleBackupsPage` | Backups page | page | Backups, [60-backups](design/wireframes-spa/screens/60-backups.html) |
| `/backups/runs` | GET | `handleBackupRunsFragment` | Backup runs list fragment (filter, load more) | fragment | Backups runs list, [60-backups](design/wireframes-spa/screens/60-backups.html) |
| `/backups/configs` | GET | `handleBackupConfigsFragment` | Backup configs tab fragment | fragment | Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html) |
| `/backups/trigger-form` | GET | `handleBackupTriggerForm` | Trigger-backup picker | fragment | Backups header "Back up now", [60-backups](design/wireframes-spa/screens/60-backups.html) |
| `/backups/trigger` | POST | `handleBackupTrigger` | Trigger backup run | mutation | Backups header "Back up now", [60-backups](design/wireframes-spa/screens/60-backups.html) |
| `/backups/runs/` | GET, POST | `handleBackupRunRoute` | Backup run detail/delete/download (see below) | page | Backups run quick look, [60-backups](design/wireframes-spa/screens/60-backups.html) |
| `/backups/configs/` | GET, POST | `handleBackupConfigActionsRoute` | Pre-backup action ordering (see below) | mutation | Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html); volumes editor, [22-config-volumes](design/wireframes-spa/screens/22-config-volumes.html) |
| `/sgc/` | GET, POST | `handleSGCRoutes` | Legacy deployment (SGC) sub-routes (see below) | redirect | retired -> redirect to /games?expand={game}; live sub-routes listed below |
| `/deployments` | GET | `handleDeploymentsListRedirect` | Deployment list alias | redirect | retired -> redirect to /games ([10-fleet](design/wireframes-spa/screens/10-fleet.html)) |
| `/deployments/` | GET, POST | `handleDeploymentRoutes` | `/deployments/{sgc_id}`: Deployment page (`?tab=settings\|sessions`); GET/POST `/deployments/{sgc_id}/settings` (`handleDeploymentSettings`, Settings tab override editor: GET reloads it (Discard), POST with `op=` changes the draft only, POST without `op` saves env overrides per key and port bindings, re-rendering the form 200 with a toast or the kept draft); POST `/deployments/{sgc_id}/env/override`, `/env/revert` (immediate per-key env patch write, no longer posted by the page), `/backup` (back up now); GET/POST `/deployments/{sgc_id}/patches/{strategy_id}` (`handleDeploymentPatchesEditor`, deployment-level config-file patch editor) | page | Deployment page, [30-deployment](design/wireframes-spa/screens/30-deployment.html), [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html), [32-deployment-sessions](design/wireframes-spa/screens/32-deployment-sessions.html), [26-deployment-patches](design/wireframes-spa/screens/26-deployment-patches.html) |
| `/deployment-settings/` | GET, POST | `handleDeploymentSettingsRedirect` | Retired Deployment Settings blade fragments (env, ports, ports save) | redirect | retired -> redirect to /deployments/{id}?tab=settings (Deployment Settings tab, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html)); no id -> /games |
| `/backup-configs/create` | POST | `handleBackupConfigCreate` | Create backup config for a volume | mutation | Volumes editor backup schedule, [22-config-volumes](design/wireframes-spa/screens/22-config-volumes.html); Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html) |
| `/backup-configs/` | POST | `handleBackupConfigDelete` | `/backup-configs/{id}/delete`: delete backup config | mutation | Volumes editor backup schedule, [22-config-volumes](design/wireframes-spa/screens/22-config-volumes.html); Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html) |
| `/shell/search` | GET | `handleShellSearch` | Jump search: games, configs, deployments by name and (Admins) servers by name or address; plain GET opens the first match | fragment | Workspace top bar jump box, [10-fleet](design/wireframes-spa/screens/10-fleet.html) header |
| `/shell/status` | GET | `handleShellStatus` | Running/crashed deployment counts plus out-of-band sidebar badges (Games, Activity, Backups, Servers for Admins) | fragment | Workspace top bar counts and sidebar badges, [10-fleet](design/wireframes-spa/screens/10-fleet.html) header |
| `GET /link/whagent` | GET | `handleShow` | whagent-net identity link prompt | auth/infra | internal fragment kept (entered from whagent-net; only when WHAGENT_UI_* set) |
| `POST /link/whagent/confirm` | POST | `handleConfirm` | Confirm identity link | auth/infra | internal fragment kept |
| `GET /link/whagent/complete` | GET | `handleComplete` | Link outcome after consent | auth/infra | internal fragment kept |
| `GET /unlink/whagent` | GET | `handleUnlinkShow` | Unlink prompt | auth/infra | internal fragment kept |
| `POST /unlink/whagent/confirm` | POST | `handleUnlinkConfirm` | Confirm unlink | auth/infra | internal fragment kept |

## Sub-routes dispatched inside prefix handlers

Paths use `{id}` placeholders; the handler parses them positionally.

### `/games/` -- `handleGameDetail`

Dispatched on `pathParts[2]`; anything else renders the Game detail page.

| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/games/{id}` | GET | `handleGameDetail` | Game detail page | page | Game page, [15-game](design/wireframes-spa/screens/15-game.html); quick look [14-fleet-game](design/wireframes-spa/screens/14-fleet-game.html) |
| `/games/{id}/edit` | GET, POST | `handleGameEdit` | Edit game form in the workspace shell (GET); save name, Steam App ID and metadata (POST), re-rendering the form with inline errors on failure | page | Game page rail Edit game, [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/default-env` | GET, POST | `handleGameDefaultEnv` | Default environment editor: GET reloads the saved form (Discard), POST `op=env-add` adds a variable to the draft, POST saves the whole draft as the env strategy's base template | mutation | Game page Default environment, [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/delete` | POST, DELETE | `handleGameDelete` | Delete game; refused unless `acknowledge=1` (the danger-zone checkbox) is posted | mutation | Game page danger zone, [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/actions` | GET, POST | `handleGameActions` -> `handleActionsEditor` | Game actions editor; GET `?fragment=form` reloads the form, POST saves the whole scope with `expected_version` (or applies a structural `op`) | mutation | Actions editor (game level), [21-config-actions](design/wireframes-spa/screens/21-config-actions.html) opened from [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/overview` | GET, POST | `handleGameOverview` | Game overview text view/edit | fragment | Game page overview, [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/workshop-panel` | GET | `handleGameWorkshopPanel` | Game workshop libraries/presets panel | fragment | Game page Workshop section, [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/presets/create` | POST | `handleCreateAddonPathPreset` | Add addon path preset | mutation | Game page Workshop section, [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/presets/{preset_id}/delete` | POST, DELETE | `handleDeleteAddonPathPreset` | Delete addon path preset | mutation | Game page Workshop section, [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/configs/{cid}/...` | -- | `handleGameConfigDetail` | Config sub-routes (next table) | -- | see below |

### `/games/{id}/configs/` -- `handleGameConfigDetail`

Dispatched on `pathParts[4]`; `new`/`create` as the config id, else the Config detail page.

| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/games/{id}/configs/{cid}` | GET | `handleGameConfigDetail` | Config detail page | page | Config page, [20-config](design/wireframes-spa/screens/20-config.html); quick look [11-fleet-config](design/wireframes-spa/screens/11-fleet-config.html) |
| `/games/{id}/configs/new` | GET | `handleGameConfigNew` | New-config form | fragment | Game page / game quick look "Add config", [15-game](design/wireframes-spa/screens/15-game.html), [14-fleet-game](design/wireframes-spa/screens/14-fleet-game.html) |
| `/games/{id}/configs/create` | POST | `handleGameConfigCreate` | Create config | mutation | Game page / game quick look "Add config", [15-game](design/wireframes-spa/screens/15-game.html) |
| `/games/{id}/configs/{cid}/edit` | POST | `handleGameConfigEdit` | Save config fields | mutation | Config edit form ([20-config](design/wireframes-spa/screens/20-config.html)) |
| `/games/{id}/configs/{cid}/settings` | GET, POST | `handleConfigSettings` | Config page settings editor (runtime and environment as one draft): GET reloads it (Discard), POST with `op` applies an env row op, without one saves | mutation | Config page Runtime and Environment, [20-config](design/wireframes-spa/screens/20-config.html) |
| `/games/{id}/configs/{cid}/deploy` | POST | `handleGameConfigDeploy` | Create a deployment of this config on a host; with `from=config-page` swaps the Config page's deployments card and toasts | mutation | Config page header "Deploy to a server" / config quick look "Deploy", [20-config](design/wireframes-spa/screens/20-config.html), [11-fleet-config](design/wireframes-spa/screens/11-fleet-config.html) |
| `/games/{id}/configs/{cid}/duplicate` | POST | `handleGameConfigDuplicate` | Copy the config's own fields (image, args, env, entrypoint, command) as "<name> copy" | mutation | Config page header / config quick look "Duplicate", [20-config](design/wireframes-spa/screens/20-config.html), [11-fleet-config](design/wireframes-spa/screens/11-fleet-config.html) |
| `/games/{id}/configs/{cid}/update-env` | POST | `handleGameConfigUpdateEnv` | Save config env template (JSON) | mutation | superseded by `/settings`, [20-config](design/wireframes-spa/screens/20-config.html) |
| `/games/{id}/configs/{cid}/delete` | POST, DELETE | `handleGameConfigDelete` | Delete config | mutation | Config page danger zone, [20-config](design/wireframes-spa/screens/20-config.html) |
| `/games/{id}/configs/{cid}/actions` | GET, POST | `handleConfigActions` -> `handleActionsEditor` | Config actions editor with inherited game actions (override, hide, reorder); same GET/POST shape as the game level | mutation | Actions editor (config level), [21-config-actions](design/wireframes-spa/screens/21-config-actions.html) |
| `/games/{id}/configs/{cid}/editor` | GET, POST | `handleGameConfigEditor` | Legacy Config Editor blade load/save | fragment | superseded by the Config page and its editors, [20-config](design/wireframes-spa/screens/20-config.html) |
| `/games/{id}/configs/{cid}/patches/{strategy_id}` | GET, POST | `handleConfigPatchesEditor` | Config-file patch editor (config level): load, save one file's patches as one scope; POST with `op=` (add/move patch, add/remove key row, rows/text switch, `preview`) changes the draft only; without `{strategy_id}` opens the first file | page | Patch editor, [24-config-patches](design/wireframes-spa/screens/24-config-patches.html) (conflict [25-config-patches-conflict](design/wireframes-spa/screens/25-config-patches-conflict.html)) |
| `/games/{id}/configs/{cid}/volumes` | GET, POST | `handleConfigVolumesEditor` | Volumes editor: GET loads the whole volume scope (`?volume=<id>` selects that volume), POST saves it with `expected_version` or applies an `op` (add volume, revert, pre-backup step moves) without saving | page | Volumes editor, [22-config-volumes](design/wireframes-spa/screens/22-config-volumes.html) |
| `/games/{id}/configs/{cid}/volumes/...` | any | `redirectToConfigVolumesEditor` | Retired per-volume create/delete/backup-config routes; 303 (or `HX-Redirect`) to the volumes editor | redirect | Volumes editor, [22-config-volumes](design/wireframes-spa/screens/22-config-volumes.html) |
| `/games/{id}/configs/{cid}/libraries/available` | GET | `handleGameConfigAvailableLibraries` | Library picker options | fragment | Config page Workshop libraries, [20-config](design/wireframes-spa/screens/20-config.html) |
| `/games/{id}/configs/{cid}/libraries/add` | POST | `handleGameConfigLibraryAdd` | Attach library to config | mutation | Config page Workshop libraries, [20-config](design/wireframes-spa/screens/20-config.html) |
| `/games/{id}/configs/{cid}/libraries/{lid}/remove` | POST | `handleGameConfigLibraryRemove` | Detach library from config | mutation | Config page Workshop libraries, [20-config](design/wireframes-spa/screens/20-config.html) |

### `/sessions/` -- `handleSessionDetail`



| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/sessions/{id}` | GET | `handleSessionDetail` | Session page; `?level=all\|warnings\|errors`, `q=` (search) and `start=`/`end=` (unix seconds) filter and range the logs | page | Session page, [41-session](design/wireframes-spa/screens/41-session.html); listed from [32-deployment-sessions](design/wireframes-spa/screens/32-deployment-sessions.html) |
| `/sessions/{id}/stop` | POST | `handleSessionStop` | Stop session | mutation | Deployment page Stop, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |
| `/sessions/{id}/actions/execute` | POST | `handleExecuteAction` | Run a game action on a live session | mutation | Deployment page Actions list, [30-deployment](design/wireframes-spa/screens/30-deployment.html); tree quick look, [12-fleet-paired](design/wireframes-spa/screens/12-fleet-paired.html) |
| `/sessions/{id}/logs/stream` | GET | `handleSessionLogsStream` | Live log stream | SSE | Session page logs, [41-session](design/wireframes-spa/screens/41-session.html) |
| `/sessions/{id}/logs/histogram` | GET | `handleLogHistogram` | Log volume histogram (JSON) | fragment | Session page logs, [41-session](design/wireframes-spa/screens/41-session.html) |
| `/sessions/{id}/logs/download` | GET | `handleSessionLogsDownload` | Download the session's whole log as text | page | Session page Download log, [41-session](design/wireframes-spa/screens/41-session.html) |

### `/sessions/deployments/` -- `handleDeploymentAction`

Path is `/sessions/deployments/{sgc_id}/{verb}`; re-renders the deployment row. A post with `from=games-tree` re-renders the Games workspace; one with `from=deployment-header` (the Deployment page header) re-renders the header in place with a toast.

| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/sessions/deployments/{sgc_id}/start` | POST | `handleDeploymentAction` | Start deployment | mutation | Games tree row / quick look, [10-fleet](design/wireframes-spa/screens/10-fleet.html); Deployment page, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |
| `/sessions/deployments/{sgc_id}/stop` | POST | `handleDeploymentAction` | Stop deployment | mutation | Games tree row / quick look, [10-fleet](design/wireframes-spa/screens/10-fleet.html); Deployment page, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |
| `/sessions/deployments/{sgc_id}/restart` | POST | `handleDeploymentAction` | Restart deployment | mutation | Games tree row / quick look, [10-fleet](design/wireframes-spa/screens/10-fleet.html); Deployment page, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |

### `/sgc/` -- `handleSGCRoutes`

Back-up-now, the Deployment page port editor, console and game commands are served under `/sgc/`; the retired Deployment Settings blade writes redirect to the Settings tab and any other `/sgc/*` path redirects to the Games tree.

| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/sgc/{id}/backup/trigger` | POST | `handleTriggerBackup` | Back up a deployment now | mutation | Games tree deployment row / quick look "Back up now", [10-fleet](design/wireframes-spa/screens/10-fleet.html), [12-fleet-paired](design/wireframes-spa/screens/12-fleet-paired.html) (the Deployment page posts `/deployments/{sgc_id}/backup`) |
| `/sgc/{id}/update-ports` | POST | `handleSGCUpdatePorts` | Save deployment port bindings (JSON) | mutation | no page posts here; the Settings tab saves ports via `/deployments/{sgc_id}/settings`, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html) |
| `/sgc/{id}/random-port` | GET | `handleSGCRandomPort` | Suggest a free in-range host port (JSON) | fragment | no page calls this; the Settings tab's "Random" is a draft op on `/deployments/{sgc_id}/settings`, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html) |
| `/sgc/{id}/console` | POST | `handleSGCConsole` | Send a console command to the live session | mutation | Deployment page Overview console, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |
| `/sgc/{id}/actions/run` | POST | `handleSGCRunAction` | Run a game command (with its arguments) on the live session | mutation | Deployment page Overview game commands, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |
| `/sgc/{id}/env/set` | POST | `redirectToDeploymentSettingsTab` | Retired blade env override set | redirect | retired -> redirect to /deployments/{id}?tab=settings (Deployment Settings tab, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html)) |
| `/sgc/{id}/env/remove` | POST | `redirectToDeploymentSettingsTab` | Retired blade env override remove | redirect | retired -> redirect to /deployments/{id}?tab=settings (Deployment Settings tab, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html)) |
| `/sgc/{id}/env/edit` | GET | `redirectToDeploymentSettingsTab` | Retired blade env override edit form | redirect | retired -> redirect to /deployments/{id}?tab=settings (Deployment Settings tab, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html)) |
| `/sgc/`, `/sgc/{id}`, other | GET | `handleDeploymentsListRedirect` / `handleSGCDetailRedirect` | Legacy SGC pages | redirect | retired -> redirect to /games or /games?expand={game} ([10-fleet](design/wireframes-spa/screens/10-fleet.html)) |

### `/deployment-settings/` -- `handleDeploymentSettingsRedirect`

Every path redirects (GET 301, other methods 303); nothing is rendered or written.

| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/deployment-settings/{sgc_id}/env` | GET | `handleDeploymentSettingsRedirect` | Retired blade env section | redirect | retired -> redirect to /deployments/{id}?tab=settings (Deployment Settings tab, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html)) |
| `/deployment-settings/{sgc_id}/ports` | GET | `handleDeploymentSettingsRedirect` | Retired blade ports section | redirect | retired -> redirect to /deployments/{id}?tab=settings (Deployment Settings tab, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html)) |
| `/deployment-settings/{sgc_id}/ports/save` | POST | `handleDeploymentSettingsRedirect` | Retired blade ports save | redirect | retired -> redirect to /deployments/{id}?tab=settings (Deployment Settings tab, [31-deployment-settings](design/wireframes-spa/screens/31-deployment-settings.html)) |

### `/infrastructure/` -- `handleInfrastructureAction`



| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/infrastructure/hosts` | GET | `handleServersLive` | Host rows and header counts the Servers page polls (`?sel={id}` keeps the selection) | fragment | Servers hosts table, [50-servers](design/wireframes-spa/screens/50-servers.html) |
| `/infrastructure/{server_id}/drain` | POST | `handleServerDrain` | Drain host (confirmed); swaps the drain controls and Scheduling cell, toast | mutation | Servers manage pane Drain, [50-servers](design/wireframes-spa/screens/50-servers.html) |
| `/infrastructure/{server_id}/undrain` | POST | `handleServerDrain` | Undrain host; swaps the drain controls and Scheduling cell, toast | mutation | Servers manage pane Undrain, [50-servers](design/wireframes-spa/screens/50-servers.html) |
| `/infrastructure/{server_id}/network` | GET, POST | `handleServerNetwork` | Network editor: GET loads/discards, POST applies a range op or saves address and ranges together | fragment | Servers manage pane Network, [50-servers](design/wireframes-spa/screens/50-servers.html) |
| `/infrastructure/{server_id}/update-address` | GET, POST | `handleInfrastructureAction` | Retired address form | redirect | retired -> redirect to /servers/{id} (Network editor) |
| `/infrastructure/{server_id}/ports/{set,remove,edit}` | GET, POST | `handleInfrastructureAction` | Retired port-range forms | redirect | retired -> redirect to /servers/{id} (Network editor) |

### `/backups/runs/` -- `handleBackupRunRoute`



| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/backups/runs/{backup_id}` | GET | `handleBackupRunDetail` | Backup run pane (htmx), else the Backups page with the run open | fragment | Backups run quick look, [60-backups](design/wireframes-spa/screens/60-backups.html) |
| `/backups/runs/{backup_id}/delete` | POST | `handleBackupRunDelete` | Delete backup run (no runs-grid control) | mutation | Backups run quick look, [60-backups](design/wireframes-spa/screens/60-backups.html) |
| `/backups/runs/{backup_id}/download` | GET | `handleBackupRunDownload` | Download backup archive | page | Backups run quick look, [60-backups](design/wireframes-spa/screens/60-backups.html) |

### `/backups/configs/` -- `handleBackupConfigActionsRoute`



| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/backups/configs/{id}/actions` | GET | `handleBackupConfigActionsList` | Pre-backup action panel | fragment | Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html); volumes editor, [22-config-volumes](design/wireframes-spa/screens/22-config-volumes.html) |
| `/backups/configs/{id}/actions/add` | POST | `handleBackupConfigActionAdd` | Attach pre-backup action | mutation | Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html) |
| `/backups/configs/{id}/actions/remove` | POST | `handleBackupConfigActionRemove` | Detach pre-backup action | mutation | Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html) |
| `/backups/configs/{id}/actions/reorder` | POST | `handleBackupConfigActionsReorder` | Reorder pre-backup actions | mutation | Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html) |

### `/backup-configs/` -- `handleBackupConfigDelete`



| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/backup-configs/{id}/delete` | POST | `handleBackupConfigDelete` | Delete backup config | mutation | Volumes editor backup schedule, [22-config-volumes](design/wireframes-spa/screens/22-config-volumes.html); Backups Schedules tab, [61-backup-schedules](design/wireframes-spa/screens/61-backup-schedules.html) |

### `/api/sessions/` -- `handleSessionStdin`



| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/api/sessions/{id}/stdin` | POST | `handleSessionStdin` | Send console input | mutation | Deployment page console, [30-deployment](design/wireframes-spa/screens/30-deployment.html) |

### `/api/deployments/` -- `handleDeploymentRowFragment`



| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/api/deployments/{sgc_id}/row` | GET | `handleDeploymentRowFragment` | One deployment row | fragment | internal fragment kept (Games tree row, [10-fleet](design/wireframes-spa/screens/10-fleet.html)) |

## Library-mounted routes

Registered by `libs/go/auth` (`Provider.Mount`) and `libs/go/grpcauth/grantflow`
(`Consent.Mount`) from `mcp_auth.go`, only when `MCP_PUBLIC_URL` is set. They
serve MCP clients, not the operator UI; none has an M10 screen.

| Pattern | Method(s) | Handler | Operation | Kind | M10 home |
|---------|-----------|---------|-----------|------|----------|
| `/.well-known/oauth-protected-resource` | GET, OPTIONS | `auth.Provider` | OAuth protected-resource metadata | auth/infra | internal fragment kept (MCP OAuth) |
| `/.well-known/oauth-authorization-server` | GET, OPTIONS | `auth.Provider` | OAuth authorization-server metadata | auth/infra | internal fragment kept (MCP OAuth) |
| `POST /register` | POST | `auth.Provider` | Dynamic client registration | auth/infra | internal fragment kept (MCP OAuth) |
| `GET /authorize` | GET | `auth.Provider` (gated by `grantflow.Consent`) | Authorize, consent gate | auth/infra | internal fragment kept (MCP OAuth) |
| `POST /token` | POST | `auth.Provider` | Token exchange | auth/infra | internal fragment kept (MCP OAuth) |
| `GET /mcp/consent/callback` | GET | `grantflow.Consent.HandleCallback` | Keycloak consent callback | auth/infra | internal fragment kept (MCP OAuth) |

## Removed routes

Retired with the Dashboard and no longer registered (requests fall through to
the `/` catch-all and 404):

- `GET /api/dashboard-summary` -- Dashboard summary counts; superseded by the
  sidebar/top-bar attention counts (Games tree,
  [10-fleet](design/wireframes-spa/screens/10-fleet.html)).
- `GET /api/dashboard-sessions` -- Dashboard running sessions; superseded by
  Activity Live now ([40-activity](design/wireframes-spa/screens/40-activity.html)).

Retired with the legacy flat Games list:

- Legacy Games list (`handleGames`, `pages.Games`) -- never registered once
  `/games` became the Games tree; superseded by the Games tree and its filter
  bar ([10-fleet](design/wireframes-spa/screens/10-fleet.html)).
