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
| `/favicon.ico` | | `FaviconHandler` | | | TBD |
| `/health` | | `handleHealth` | | | TBD |
| `/auth/login` | | `auth.HandleLogin` | | | TBD |
| `/auth/callback` | | `auth.HandleCallback` | | | TBD |
| `/auth/logout` | | `auth.HandleLogout` | | | TBD |
| `/select-server` | | `handleSelectServer` | | | TBD |
| `/` | | `handleHome` | | | TBD |
| `/sessions` | | `handleSessionsRedirect` | | | TBD |
| `/sessions/` | | `handleSessionDetail` | | | TBD |
| `/sessions/deployments/` | | `handleDeploymentAction` | | | TBD |
| `/sessions/start` | | `handleSessionStart` | | | TBD |
| `/api/sessions/check-active` | | `handleCheckActiveSession` | | | TBD |
| `/api/sessions/historical-logs` | | `handleHistoricalLogs` | | | TBD |
| `/api/sessions/` | | `handleSessionStdin` | | | TBD |
| `/api/deployments/` | | `handleDeploymentRowFragment` | | | TBD |
| `/api/live/deployments` | | `handleDeploymentsLiveSSE` | | | TBD |
| `/activity` | | `handleActivity` | | | TBD |
| `/api/live/activity` | | `handleActivityLiveSSE` | | | TBD |
| `/games` | | `handleGames` | | | TBD |
| `/games/new` | | `handleGameNew` | | | TBD |
| `/games/create` | | `handleGameCreate` | | | TBD |
| `/games/` | | `handleGameDetail` | | | TBD |
| `/docs/config-strategies` | | `handleConfigStrategiesDocs` | | | TBD |
| `/servers` | | `handleServersRedirect` | | | TBD |
| `/servers/` | | `handleServerDetailRedirect` | | | TBD |
| `/infrastructure` | | `handleInfrastructure` | | | TBD |
| `/infrastructure/` | | `handleInfrastructureAction` | | | TBD |
| `/workshop` | | `handleWorkshopPage` | | | TBD |
| `/workshop/library` | | `handleWorkshopLibraryRedirect` | | | TBD |
| `/workshop/search` | | `handleWorkshopSearch` | | | TBD |
| `/workshop/addon` | | `handleWorkshopAddonDetail` | | | TBD |
| `/workshop/library-detail` | | `handleLibraryDetail` | | | TBD |
| `/workshop/create-library` | | `handleCreateLibrary` | | | TBD |
| `/workshop/delete-library` | | `handleDeleteLibrary` | | | TBD |
| `/workshop/add-addon-to-library` | | `handleAddAddonToLibrary` | | | TBD |
| `/workshop/remove-addon-from-library` | | `handleRemoveAddonFromLibrary` | | | TBD |
| `/workshop/add-library-reference` | | `handleAddLibraryReference` | | | TBD |
| `/workshop/remove-library-reference` | | `handleRemoveLibraryReference` | | | TBD |
| `/workshop/installations` | | `handleWorkshopInstallations` | | | TBD |
| `/workshop/install` | | `handleInstallAddon` | | | TBD |
| `/workshop/remove` | | `handleRemoveInstallation` | | | TBD |
| `/workshop/reset` | | `handleResetInstallation` | | | TBD |
| `/workshop/fetch-metadata` | | `handleFetchAddonMetadata` | | | TBD |
| `/workshop/create-addon` | | `handleCreateAddon` | | | TBD |
| `/workshop/update-addon-details` | | `handleUpdateAddonDetails` | | | TBD |
| `/workshop/update-library` | | `handleUpdateLibrary` | | | TBD |
| `/workshop/delete-addon` | | `handleDeleteAddon` | | | TBD |
| `/workshop/api/available-addons` | | `handleAvailableAddons` | | | TBD |
| `/workshop/api/available-libraries` | | `handleAvailableLibraries` | | | TBD |
| `/workshop/api/presets-for-game` | | `handlePresetsForGame` | | | TBD |
| `/workshop/batch-status` | | `handleWorkshopBatchStatus` | | | TBD |
| `/workshop/cache` | | `handleWorkshopCache` | | | TBD |
| `/workshop/cache-blade` | | `handleWorkshopCacheBlade` | | | TBD |
| `/workshop/cache/verify` | | `handleWorkshopCacheVerify` | | | TBD |
| `/workshop/cache/evict` | | `handleWorkshopCacheEvict` | | | TBD |
| `/workshop/bulk-add-collection` | | `handleBulkAddCollection` | | | TBD |
| `/workshop/batch-create-addons` | | `handleBatchCreateAddons` | | | TBD |
| `/workshop/conflicts` | | `handleWorkshopLibraryConflicts` | | | TBD |
| `/workshop/conflicts/resolve` | | `handleResolveLibraryMigrationConflict` | | | TBD |
| `/backups` | | `handleBackupsPage` | | | TBD |
| `/backups/runs` | | `handleBackupRunsFragment` | | | TBD |
| `/backups/configs` | | `handleBackupConfigsFragment` | | | TBD |
| `/backups/trigger-form` | | `handleBackupTriggerForm` | | | TBD |
| `/backups/trigger` | | `handleBackupTrigger` | | | TBD |
| `/backups/runs/` | | `handleBackupRunRoute` | | | TBD |
| `/backups/configs/` | | `handleBackupConfigActionsRoute` | | | TBD |
| `/sgc/` | | `handleSGCRoutes` | | | TBD |
| `/deployments` | | `handleDeploymentsListRedirect` | | | TBD |
| `/deployments/` | | `handleDeploymentDetailRedirectRoute` | | | TBD |
| `/deployment-settings/` | | `handleDeploymentSettingsRoutes` | | | TBD |
| `/backup-configs/create` | | `handleBackupConfigCreate` | | | TBD |
| `/backup-configs/` | | `handleBackupConfigDelete` | | | TBD |
| `/api/dashboard-summary` | | `handleDashboardSummary` | | | TBD |
| `/api/dashboard-sessions` | | `handleDashboardSessions` | | | TBD |
| `GET /link/whagent` | | `handleShow` | | | TBD |
| `POST /link/whagent/confirm` | | `handleConfirm` | | | TBD |
| `GET /link/whagent/complete` | | `handleComplete` | | | TBD |
| `GET /unlink/whagent` | | `handleUnlinkShow` | | | TBD |
| `POST /unlink/whagent/confirm` | | `handleUnlinkConfirm` | | | TBD |

## Sub-routes dispatched inside prefix handlers

<!-- Filled in during Implementation: handleGameDetail, handleGameConfigDetail,
handleSGCRoutes, handleDeploymentSettingsRoutes, handleInfrastructureAction,
handleBackupRunRoute, handleBackupConfigActionsRoute, /backup-configs/*,
/sessions/deployments/*. -->

## Library-mounted routes

<!-- Filled in during Implementation: auth.Provider.Mount and
grantflow.Consent.Mount (mcp_auth.go), mounted only when MCP_PUBLIC_URL is set. -->
