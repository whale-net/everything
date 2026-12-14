package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// handleBackupsPage renders "/backups" in the workspace shell: the runs tab
// (filters, list, optional ?run= detail pane) or ?tab=schedules.
func (app *App) handleBackupsPage(w http.ResponseWriter, r *http.Request) {
	app.renderBackupsWorkspace(w, r, selectedRunFromQuery(r.URL.Query()))
}

// renderBackupsWorkspace renders the full Backups page; selectedID > 0 opens
// that run's detail pane, and an unknown run 404s.
func (app *App) renderBackupsWorkspace(w http.ResponseWriter, r *http.Request, selectedID int64) {
	ctx := r.Context()
	user := htmxauth.GetUser(ctx)

	layoutData, err := app.buildTemplLayoutData(r, "Backups", "Backups", user, nil)
	if err != nil {
		log.Printf("ERROR: backups: failed to build layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	data := pages.BackupsWorkspaceData{
		Workspace: components.WorkspaceData{Layout: layoutData, Active: components.SectionBackups},
		Tab:       pages.BackupsTabRuns,
	}
	if r.URL.Query().Get("tab") == string(pages.BackupsTabSchedules) && selectedID == 0 {
		data.Tab = pages.BackupsTabSchedules
	}

	now := shellNow()
	fleet := app.loadBackupFleet(ctx)
	data.BackupNow = fleet.backupNowOptions()

	if data.Tab == pages.BackupsTabSchedules {
		data.FailedToday = app.countBackupRunsFailedToday(ctx, now)
		data.Schedules = app.buildBackupSchedulesData(ctx, parseBackupSchedulesFilter(r.URL.Query()), fleet, now)
	} else {
		filter := parseBackupRunsFilter(r)
		if selectedID > 0 {
			detail, found, err := app.buildBackupRunDetailData(ctx, selectedID, fleet)
			if err != nil {
				log.Printf("ERROR: backups: failed to fetch backup run %d: %v", selectedID, err)
				http.Error(w, "Internal server error", http.StatusInternalServerError)
				return
			}
			if !found {
				http.NotFound(w, r)
				return
			}
			detail.CloseURL = pages.BackupRunsURL(backupRunsFilterValues(filter), 0)
			detail.Now = now
			data.Selected = &detail
		}
		data.FailedToday = app.countBackupRunsFailedToday(ctx, now)
		data.FilterOptions = fleet.filterOptions()

		resp, listErr := app.grpc.ListBackups(ctx, filter)
		if listErr != nil {
			log.Printf("ERROR: backups: failed to fetch fleet-wide backups: %v", listErr)
		}
		data.Runs = backupRunsFragmentData(resp, filter, listErr)
		data.Runs.SelectedID = selectedID
		data.Runs.Now = now
		data.Runs.GameNames = fleet.gameNamesByVolume()
	}

	if err := RenderTempl(w, r, "Backups", pages.BackupsWorkspacePage(data)); err != nil {
		log.Printf("ERROR: backups: failed to render template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleBackupRunsFragment serves "/backups/runs", the htmx target both
// backupRunsFilterBar's filter submit and BackupRunsFragment's "Load more"
// button hit (pages/backups.templ) -- it renders exactly the swapped
// fragment (table + pagination control), not the full page, matching
// handlers_games.go's pages.GameOverview(...).Render(ctx, w) direct-render
// convention for htmx fragments.
func (app *App) handleBackupRunsFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	filter := parseBackupRunsFilter(r)
	fragData := app.backupRunsFragment(ctx, filter, selectedRunFromQuery(r.URL.Query()))
	if err := pages.BackupRunsFragment(fragData).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render backup runs fragment: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleBackupConfigsFragment serves "/backups/configs", the htmx target
// both backupConfigsFilterBar's filter submit and BackupConfigsFragment's
// "Load more" button hit (pages/backups.templ) -- mirrors
// handleBackupRunsFragment's shape for the "Backup configs" tab (FR9-FR11).
func (app *App) handleBackupConfigsFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	filter := parseBackupConfigsFilter(r)
	resp, listErr := app.grpc.ListBackupConfigsFleet(ctx, filter)
	if listErr != nil {
		log.Printf("ERROR: backups: failed to fetch fleet-wide backup configs: %v", listErr)
	}

	fragData := backupConfigsFragmentData(resp, filter, listErr)
	if err := pages.BackupConfigsFragment(fragData).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render backup configs fragment: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleBackupRunDetail serves "/backups/runs/{backup_id}": an htmx request
// gets the detail pane fragment, a plain GET the full Backups page with that
// run's pane open. An unknown id 404s.
func (app *App) handleBackupRunDetail(w http.ResponseWriter, r *http.Request) {
	backupID, ok := parseBackupRunID(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("HX-Request") == "" {
		app.renderBackupsWorkspace(w, r, backupID)
		return
	}

	ctx := r.Context()
	data, found, err := app.buildBackupRunDetailData(ctx, backupID, app.loadBackupFleet(ctx))
	data.Now = shellNow()
	if err != nil {
		log.Printf("ERROR: backups: failed to fetch backup run %d: %v", backupID, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if err := pages.BackupRunDetailPane(data).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render backup run detail pane: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// buildBackupRunDetailData loads one run plus its display names, its
// schedule and pre-backup actions, and the last good backup of the same
// deployment volume. found is false on NotFound.
func (app *App) buildBackupRunDetailData(ctx context.Context, backupID int64, fleet backupFleet) (pages.BackupRunDetailData, bool, error) {
	backup, err := app.grpc.GetBackup(ctx, backupID)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return pages.BackupRunDetailData{}, false, nil
		}
		return pages.BackupRunDetailData{}, false, err
	}

	data := pages.BackupRunDetailData{Backup: backup}
	fleet.resolveRunNames(&data)

	// Actions come from the run's BackupConfig; there is no per-run record.
	if backup.BackupConfigId != 0 {
		data.HasBackupConfig = true
		actions, err := app.grpc.ListBackupConfigActions(ctx, backup.BackupConfigId)
		if err != nil {
			log.Printf("WARNING: backups: failed to list pre-backup actions for backup config %d (run %d): %v", backup.BackupConfigId, backupID, err)
		} else {
			data.Actions = actions
		}
	}
	if backup.Status != "completed" {
		data.LastGood = app.lastGoodBackup(ctx, backup)
	}
	return data, true, nil
}

// lastGoodBackup is the newest completed run of the same deployment volume,
// or nil when there is none or the lookup failed.
func (app *App) lastGoodBackup(ctx context.Context, backup *manmanpb.Backup) *manmanpb.Backup {
	if backup.ServerGameConfigId == 0 {
		return nil
	}
	resp, err := app.grpc.ListBackups(ctx, BackupListFilter{
		ServerGameConfigID: backup.ServerGameConfigId,
		VolumeID:           backup.VolumeId,
		Status:             "completed",
		PageSize:           1,
	})
	if err != nil {
		log.Printf("WARNING: backups: failed to find the last good backup for run %d: %v", backup.BackupId, err)
		return nil
	}
	for _, b := range resp.GetBackups() {
		if b.GetStatus() == "completed" && b.GetBackupId() != backup.BackupId {
			return b
		}
	}
	return nil
}

// countBackupRunsFailedToday counts the runs that failed today by the same
// rule as the sidebar's Backups badge.
func (app *App) countBackupRunsFailedToday(ctx context.Context, now time.Time) int {
	resp, err := app.grpc.ListBackups(ctx, BackupListFilter{Status: "failed", PageSize: 100})
	if err != nil {
		log.Printf("WARNING: backups: failed to count today's failed runs: %v", err)
		return 0
	}
	return backupRunsFailedToday(resp.GetBackups(), now)
}

// backupRunsFailedToday is the "failed today" rule shared by the sidebar's
// Backups badge and the Backups page: a failed run created since local
// midnight.
func backupRunsFailedToday(backups []*manmanpb.Backup, now time.Time) int {
	today := activityTodayStart(now)
	n := 0
	for _, b := range backups {
		if b.GetStatus() == "failed" && b.GetCreatedAt() >= today {
			n++
		}
	}
	return n
}

// handleBackupRunDelete serves "POST /backups/runs/{backup_id}/delete"
// (root plan #2777, task #2815 -- FR7, FR8): deletes one backup run via the
// API's existing DeleteBackup RPC, which deletes the S3 object first and
// only then soft-deletes the row (manmanv2/api/handlers/backup.go) -- this
// handler wires that behavior to the fleet surface as-is and does not add a
// second, UI-side S3 delete path. It always re-renders the same
// BackupRunsFragment the row's own view was showing (via
// backupRunsFilterFromReferer), whether the delete succeeded or not, so a
// successful delete simply drops the row from the refreshed list and a
// failed one leaves it in place with an inline notice -- neither path
// returns a 500 for an expected API error.
func (app *App) handleBackupRunDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// "/backups/runs/{backup_id}/delete"
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) != 4 || pathParts[3] != "delete" {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	backupID, err := strconv.ParseInt(pathParts[2], 10, 64)
	if err != nil {
		http.Error(w, "Invalid backup ID", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	filter := backupRunsFilterFromReferer(r)

	var notice, variant string
	if err := app.grpc.DeleteBackup(ctx, backupID); err != nil {
		switch status.Code(err) {
		case codes.FailedPrecondition:
			notice = "This run has no archive uploaded yet -- wait for it to finish or fail before deleting it."
			variant = "warning"
		case codes.NotFound:
			notice = "This backup run was not found -- it may already have been deleted."
			variant = "warning"
		default:
			log.Printf("ERROR: backups: failed to delete backup run %d: %v", backupID, err)
			notice = "Failed to delete backup run. Try again."
			variant = "error"
		}
	}

	resp, listErr := app.grpc.ListBackups(ctx, filter)
	if listErr != nil {
		log.Printf("ERROR: backups: failed to refresh backup runs after delete attempt on %d: %v", backupID, listErr)
	}
	fragData := backupRunsFragmentData(resp, filter, listErr)
	fragData.DeleteNotice = notice
	fragData.DeleteNoticeVariant = variant
	if err := pages.BackupRunsFragment(fragData).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render backup runs fragment after delete: %v", err)

		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleBackupRunDownload serves "GET /backups/runs/{backup_id}/download":
// mints a fresh short-lived pre-signed public S3 URL for the run's archive
// via the API's GetBackupDownloadURL RPC and redirects the browser straight
// to it, rather than ever rendering a presigned URL server-side into the
// detail page -- that URL would go stale the moment its TTL passes, and the
// detail page is a static GET that can be viewed long after it was
// generated. A run with no archive yet (pending/running/failed) gets an
// inline notice instead of a 500.
func (app *App) handleBackupRunDownload(w http.ResponseWriter, r *http.Request) {
	// "/backups/runs/{backup_id}/download"
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) != 4 || pathParts[3] != "download" {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	backupID, err := strconv.ParseInt(pathParts[2], 10, 64)
	if err != nil {
		http.Error(w, "Invalid backup ID", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	resp, err := app.grpc.GetBackupDownloadURL(ctx, backupID)
	if err != nil {
		switch status.Code(err) {
		case codes.NotFound:
			http.NotFound(w, r)
			return
		case codes.FailedPrecondition:
			http.Error(w, "This run has no archive uploaded yet.", http.StatusConflict)
			return
		default:
			log.Printf("ERROR: backups: failed to get download URL for backup run %d: %v", backupID, err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
	}

	http.Redirect(w, r, resp.PresignedUrl, http.StatusFound)
}

// handleBackupRunRoute dispatches the "/backups/runs/" subtree (registered
// once in main.go's setupRoutes) between the shapes it serves: "POST
// /backups/runs/{id}/delete" (task #2815, FR7/FR8), "GET /backups/runs/
// {id}/download" (backup detail download link), and "GET /backups/runs/
// {id}" (task #2814, FR6). net/http.ServeMux panics at registration time if
// two handlers are registered on the same pattern, so these handlers stay as
// separate functions and this dispatches between them on the trailing path
// segment -- not on method alone, so a non-POST request to the delete path
// still reaches handleBackupRunDelete and gets its own 405 rather than
// falling through to handleBackupRunDetail's id parsing (which would
// otherwise 404 on the non-numeric "delete"/"download" segment).
func (app *App) handleBackupRunRoute(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.Trim(r.URL.Path, "/")
	switch {
	case strings.HasSuffix(trimmed, "/delete"):
		app.handleBackupRunDelete(w, r)
	case strings.HasSuffix(trimmed, "/download"):
		app.handleBackupRunDownload(w, r)
	default:
		app.handleBackupRunDetail(w, r)
	}
}

// parseBackupRunID extracts the backup id from "/backups/runs/{id}", the
// only sub-route "/backups/runs/" (registered as a subtree pattern
// alongside the exact-match "/backups/runs" fragment route) serves --
// matching handleGameDetail's (handlers_games.go) manual path-segment
// convention rather than net/http's newer "{wildcard}" mux patterns, so
// every route in this file stays on the one parsing style. A non-numeric or
// non-positive id is treated the same as "unknown id" (404), not a 400 --
// there is no meaningful distinction a Server Manager would act on
// differently.
func parseBackupRunID(path string) (int64, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 3 {
		return 0, false
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// backupFleet is the fleet-wide name lookup the runs tab renders from: every
// deployment with its server, config and game, and every backup schedule.
// Each half degrades to empty on a failed lookup rather than failing the page.
type backupFleet struct {
	deployments []backupDeployment
	schedules   []*manmanpb.BackupConfigListItem
	// schedulesErr is the failed schedule lookup, if any.
	schedulesErr error
}

// backupDeployment is one deployment (SGC) with its display names.
type backupDeployment struct {
	SGC        *manmanpb.ServerGameConfig
	ServerName string
	ConfigName string
	GameName   string
}

// label is the deployment as the runs tab names it: "vanilla on host-01".
func (d backupDeployment) label() string {
	return pages.BackupDeploymentLabel(d.ConfigName, d.ServerName)
}

// loadBackupFleet resolves deployments via ListServers -> per-server
// ListServerGameConfigs -> GameConfig/Game names (as Activity does), and
// schedules via ListBackupConfigItems.
func (app *App) loadBackupFleet(ctx context.Context) backupFleet {
	var fleet backupFleet
	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("WARNING: backups: failed to list servers for deployment names: %v", err)
	} else {
		sgcByID, serverByID := app.resolveFleetWideActivitySet(ctx, servers)
		gameConfigByID, gameByID := app.activityDisplayNames(ctx, sgcByID)
		for _, sgc := range sgcByID {
			server := serverByID[sgc.ServerId]
			gameConfig := gameConfigByID[sgc.GameConfigId]
			if server == nil || gameConfig == nil {
				continue
			}
			dep := backupDeployment{SGC: sgc, ServerName: server.Name, ConfigName: gameConfig.Name}
			if game := gameByID[gameConfig.GameId]; game != nil {
				dep.GameName = game.Name
			}
			fleet.deployments = append(fleet.deployments, dep)
		}
		sort.Slice(fleet.deployments, func(i, j int) bool {
			return fleet.deployments[i].label() < fleet.deployments[j].label()
		})
	}
	fleet.schedules, fleet.schedulesErr = app.grpc.ListBackupConfigItems(ctx)
	if fleet.schedulesErr != nil {
		log.Printf("WARNING: backups: failed to list backup schedules: %v", fleet.schedulesErr)
	}
	return fleet
}

// backupSchedulesBestEffort lists every backup schedule, or none on failure.
func (app *App) backupSchedulesBestEffort(ctx context.Context) []*manmanpb.BackupConfigListItem {
	items, err := app.grpc.ListBackupConfigItems(ctx)
	if err != nil {
		log.Printf("WARNING: backups: failed to list backup schedules for display names: %v", err)
		return nil
	}
	return items
}

func (f backupFleet) deployment(sgcID int64) (backupDeployment, bool) {
	for _, d := range f.deployments {
		if d.SGC.ServerGameConfigId == sgcID {
			return d, true
		}
	}
	return backupDeployment{}, false
}

// filterOptions is the runs filter bar's deployment picker.
func (f backupFleet) filterOptions() pages.BackupRunsFilterOptions {
	var options pages.BackupRunsFilterOptions
	for _, d := range f.deployments {
		options.ServerGameConfigs = append(options.ServerGameConfigs, components.SelectOption{
			Value: strconv.FormatInt(d.SGC.ServerGameConfigId, 10),
			Label: d.label(),
		})
	}
	return options
}

// backupNowOptions pairs every deployment with each backup schedule on its
// config; a config with several scheduled volumes names the volume too.
func (f backupFleet) backupNowOptions() []pages.BackupNowOption {
	var out []pages.BackupNowOption
	for _, d := range f.deployments {
		var matches []*manmanpb.BackupConfigListItem
		for _, item := range f.schedules {
			if item.Config != nil && item.GameConfigId == d.SGC.GameConfigId {
				matches = append(matches, item)
			}
		}
		for _, item := range matches {
			label := d.label()
			if len(matches) > 1 {
				label += " / " + item.VolumeName
			}
			out = append(out, pages.BackupNowOption{
				ServerGameConfigID: d.SGC.ServerGameConfigId,
				BackupConfigID:     item.Config.BackupConfigId,
				Label:              label,
			})
		}
	}
	return out
}

// gameNamesByVolume maps each scheduled volume to its game, so a run row can
// lead with the game name its list item does not carry.
func (f backupFleet) gameNamesByVolume() map[int64]string {
	out := make(map[int64]string, len(f.schedules))
	for _, item := range f.schedules {
		if item.Config != nil && item.GameName != "" {
			out[item.Config.VolumeId] = item.GameName
		}
	}
	return out
}

// resolveRunNames fills a run pane's deployment, game, volume and schedule
// from the fleet lookup; anything unresolved stays empty and the pane falls
// back to the raw id.
func (f backupFleet) resolveRunNames(data *pages.BackupRunDetailData) {
	backup := data.Backup
	if d, ok := f.deployment(backup.ServerGameConfigId); ok {
		data.ServerName, data.ConfigName, data.GameName = d.ServerName, d.ConfigName, d.GameName
	}
	for _, item := range f.schedules {
		if item.Config == nil {
			continue
		}
		if item.Config.VolumeId == backup.VolumeId {
			data.VolumeName = item.VolumeName
			if data.GameName == "" {
				data.GameName = item.GameName
			}
		}
		if backup.BackupConfigId != 0 && item.Config.BackupConfigId == backup.BackupConfigId {
			data.BackupConfigLabel = fmt.Sprintf("%s / %s", item.GameConfigName, item.VolumeName)
			data.Schedule = item.Config
			data.ScheduleGameID, data.ScheduleGameConfigID = item.GameId, item.GameConfigId
		}
	}
}

// parseBackupSchedulesFilter reads the Schedules tab's ?config= and
// ?state= filters; unknown values mean all.
func parseBackupSchedulesFilter(q url.Values) pages.BackupSchedulesFilter {
	var f pages.BackupSchedulesFilter
	if id, err := strconv.ParseInt(q.Get("config"), 10, 64); err == nil && id > 0 {
		f.GameConfigID = id
	}
	switch s := q.Get("state"); s {
	case pages.BackupScheduleStateEnabled, pages.BackupScheduleStateOff:
		f.State = s
	}
	return f
}

// backupScheduleMatches reports whether a schedule passes the tab's filter.
func backupScheduleMatches(f pages.BackupSchedulesFilter, item *manmanpb.BackupConfigListItem) bool {
	if f.GameConfigID > 0 && item.GameConfigId != f.GameConfigID {
		return false
	}
	switch f.State {
	case pages.BackupScheduleStateEnabled:
		return item.Config.Enabled
	case pages.BackupScheduleStateOff:
		return !item.Config.Enabled
	}
	return true
}

// buildBackupSchedulesData assembles the Schedules tab: each matching
// schedule with its pre-backup actions, newest run and deployed hosts, plus
// the volumes no schedule covers. Lookups other than the schedule list
// degrade per cell rather than failing the tab.
func (app *App) buildBackupSchedulesData(ctx context.Context, filter pages.BackupSchedulesFilter, fleet backupFleet, now time.Time) pages.BackupSchedulesData {
	data := pages.BackupSchedulesData{Filter: filter, Now: now}
	if fleet.schedulesErr != nil {
		data.Err = "Failed to load backup schedules. Try again."
		return data
	}

	hostsByConfig := map[int64][]string{}
	for _, d := range fleet.deployments {
		hosts := hostsByConfig[d.SGC.GameConfigId]
		if !slices.Contains(hosts, d.ServerName) {
			hostsByConfig[d.SGC.GameConfigId] = append(hosts, d.ServerName)
		}
	}
	for _, hosts := range hostsByConfig {
		sort.Strings(hosts)
	}
	lastRuns := app.backupScheduleLastRuns(ctx)

	scheduled := map[int64]bool{}
	seenConfig := map[int64]bool{}
	for _, item := range fleet.schedules {
		if item.Config == nil {
			continue
		}
		scheduled[item.Config.VolumeId] = true
		if !seenConfig[item.GameConfigId] {
			seenConfig[item.GameConfigId] = true
			data.ConfigOptions = append(data.ConfigOptions, components.SelectOption{
				Value: strconv.FormatInt(item.GameConfigId, 10),
				Label: item.GameName + " / " + item.GameConfigName,
			})
		}
		if !backupScheduleMatches(filter, item) {
			continue
		}
		row := pages.BackupScheduleRow{
			Item:      item,
			LastRun:   lastRuns[item.Config.BackupConfigId],
			AppliesTo: hostsByConfig[item.GameConfigId],
		}
		row.PreBackupActions, row.ActionsUnavailable = app.backupSchedulePreActions(ctx, item.Config.BackupConfigId)
		data.Rows = append(data.Rows, row)
	}
	sort.SliceStable(data.ConfigOptions, func(i, j int) bool {
		return data.ConfigOptions[i].Label < data.ConfigOptions[j].Label
	})
	data.Unscheduled = app.unscheduledBackupVolumes(ctx, scheduled, filter.GameConfigID)
	return data
}

// backupSchedulePreActions names a schedule's pre-backup actions in run
// order; unavailable is true when the lookup failed.
func (app *App) backupSchedulePreActions(ctx context.Context, backupConfigID int64) (names []string, unavailable bool) {
	items, err := app.grpc.ListBackupConfigActions(ctx, backupConfigID)
	if err != nil {
		log.Printf("WARNING: backups: failed to list pre-backup actions for backup config %d: %v", backupConfigID, err)
		return nil, true
	}
	sorted := slices.Clone(items)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].DisplayOrder < sorted[j].DisplayOrder })
	for _, a := range sorted {
		name := a.Name
		if name == "" {
			name = a.CommandTemplate
		}
		names = append(names, name)
	}
	return names, false
}

// backupScheduleLastRuns maps each schedule to its newest run among the
// fleet's recent runs; a schedule whose last run is older falls back to its
// own last-backup time.
func (app *App) backupScheduleLastRuns(ctx context.Context) map[int64]*manmanpb.Backup {
	out := map[int64]*manmanpb.Backup{}
	resp, err := app.grpc.ListBackups(ctx, BackupListFilter{PageSize: 100})
	if err != nil {
		log.Printf("WARNING: backups: failed to list recent runs for the schedules tab: %v", err)
		return out
	}
	runs := resp.GetBackups()
	for _, item := range resp.GetItems() {
		runs = append(runs, item.GetBackup())
	}
	for _, b := range runs {
		if b == nil || b.BackupConfigId == 0 {
			continue
		}
		if cur := out[b.BackupConfigId]; cur == nil || b.CreatedAt > cur.CreatedAt {
			out[b.BackupConfigId] = b
		}
	}
	return out
}

// unscheduledBackupVolumes lists every writable config volume (within
// configID when set) that no schedule covers. Read-only volumes never
// change, so they need no schedule.
func (app *App) unscheduledBackupVolumes(ctx context.Context, scheduled map[int64]bool, configID int64) []pages.UnscheduledVolume {
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		log.Printf("WARNING: backups: failed to list games for unscheduled volumes: %v", err)
		return nil
	}
	gameNames := make(map[int64]string, len(games))
	for _, g := range games {
		gameNames[g.GameId] = g.Name
	}
	configs, err := app.grpc.ListGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: backups: failed to list game configs for unscheduled volumes: %v", err)
		return nil
	}
	var out []pages.UnscheduledVolume
	for _, cfg := range configs {
		if configID > 0 && cfg.ConfigId != configID {
			continue
		}
		vols, err := app.grpc.ListGameConfigVolumes(ctx, cfg.ConfigId)
		if err != nil {
			log.Printf("WARNING: backups: failed to list volumes of config %d: %v", cfg.ConfigId, err)
			continue
		}
		for _, v := range vols {
			if v.ReadOnly || scheduled[v.VolumeId] {
				continue
			}
			out = append(out, pages.UnscheduledVolume{
				GameID: cfg.GameId, GameName: gameNames[cfg.GameId],
				ConfigID: cfg.ConfigId, ConfigName: cfg.Name,
				VolumeID: v.VolumeId, VolumeName: v.Name,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.GameName != b.GameName {
			return a.GameName < b.GameName
		}
		if a.ConfigName != b.ConfigName {
			return a.ConfigName < b.ConfigName
		}
		return a.VolumeName < b.VolumeName
	})
	return out
}

// backupRunsFragment lists one page of runs for the fragment routes, with
// the names and selection the rows render.
func (app *App) backupRunsFragment(ctx context.Context, filter BackupListFilter, selectedID int64) pages.BackupRunsFragmentData {
	gameNames := backupFleet{schedules: app.backupSchedulesBestEffort(ctx)}.gameNamesByVolume()
	resp, listErr := app.grpc.ListBackups(ctx, filter)
	if listErr != nil {
		log.Printf("ERROR: backups: failed to fetch fleet-wide backups: %v", listErr)
	}
	data := backupRunsFragmentData(resp, filter, listErr)
	data.SelectedID = selectedID
	data.Now = shellNow()
	data.GameNames = gameNames
	return data
}

// selectedRunFromQuery is the open run (?run=) of a runs view, or 0.
func selectedRunFromQuery(q url.Values) int64 {
	if v, err := strconv.ParseInt(q.Get("run"), 10, 64); err == nil && v > 0 {
		return v
	}
	return 0
}

// parseBackupConfigsFilter reads FR10's filter set plus paging off the
// request query string, mirroring parseBackupRunsFilter -- both "/backups"
// (first page, filters usually absent) and "/backups/configs" (filter-bar
// submit or "Load more") share this one parser. "enabled" parses to nil
// (unset) unless it is exactly "true" or "false", so an unrecognized or
// missing value never accidentally filters on a tri-state value.
func parseBackupConfigsFilter(r *http.Request) BackupConfigListFilter {
	q := r.URL.Query()
	filter := BackupConfigListFilter{
		PageToken: q.Get("page_token"),
	}
	if v, err := strconv.ParseInt(q.Get("volume_id"), 10, 64); err == nil {
		filter.VolumeID = v
	}
	if v, err := strconv.ParseInt(q.Get("game_config_id"), 10, 64); err == nil {
		filter.GameConfigID = v
	}
	switch q.Get("enabled") {
	case "true":
		enabled := true
		filter.Enabled = &enabled
	case "false":
		enabled := false
		filter.Enabled = &enabled
	}
	return filter
}

// backupConfigsFragmentData assembles pages.BackupConfigsFragmentData from a
// ListBackupConfigsFleet response plus the filter that produced it,
// mirroring backupRunsFragmentData -- the filter round-trips back into
// BackupConfigsFilterValues so the filter bar redisplays what was just
// submitted and so paging (nextConfigPageQuery) carries it forward.
// listErr non-nil means the ListBackupConfigsFleet call itself failed
// (resp is nil): the fragment renders an inline error alert instead of the
// table rather than the caller returning a bare 500.
func backupConfigsFragmentData(resp *manmanpb.ListBackupConfigsResponse, filter BackupConfigListFilter, listErr error) pages.BackupConfigsFragmentData {
	data := pages.BackupConfigsFragmentData{
		Filter: backupConfigsFilterValues(filter),
	}
	if listErr != nil {
		data.Err = "Failed to load backup configs. Try again."
		return data
	}
	data.Items = resp.Items
	data.NextPageToken = resp.NextPageToken
	return data
}

// backupConfigsFilterValues renders BackupConfigListFilter's fields as
// strings for the filter bar's <input>/<select>s, mirroring
// backupRunsFilterValues -- 0 (unset) becomes "" for the ID filters, and a
// nil Enabled becomes "" (matching the filter bar's "All" option) rather
// than a stringified "false".
func backupConfigsFilterValues(filter BackupConfigListFilter) pages.BackupConfigsFilterValues {
	values := pages.BackupConfigsFilterValues{
		VolumeID:     formatFilterID(filter.VolumeID),
		GameConfigID: formatFilterID(filter.GameConfigID),
	}
	if filter.Enabled != nil {
		values.Enabled = strconv.FormatBool(*filter.Enabled)
	}
	return values

}

// parseBackupRunsFilter reads FR4's filter set plus paging off the request
// query string -- both "/backups" (first page, filters usually absent) and
// "/backups/runs" (filter-bar submit or "Load more") share this one
// parser so the two routes can never drift on what a given query param
// means. A missing or non-numeric ID filter parses as 0, i.e. unset,
// matching BackupListFilter's zero-value-means-unset convention.
func parseBackupRunsFilter(r *http.Request) BackupListFilter {
	return backupRunsFilterFromQuery(r.URL.Query())
}

// backupRunsFilterFromReferer reconstructs the filter+page that was active
// on whichever "/backups" or "/backups/runs" view a delete request
// (handleBackupRunDelete) came from, so the refreshed fragment it returns
// matches the view the row was deleted from rather than resetting to the
// unfiltered first page. This works because both the filter bar and "Load
// more" set hx-push-url="true" (pages/backups.templ), keeping the browser's
// address bar -- and therefore the Referer header a same-page htmx request
// carries -- in sync with the current filter and page_token. A missing or
// unparsable Referer degrades to the unfiltered first page rather than
// failing the delete itself.
func backupRunsFilterFromReferer(r *http.Request) BackupListFilter {
	u, err := url.Parse(r.Referer())
	if err != nil {
		return BackupListFilter{}
	}
	return backupRunsFilterFromQuery(u.Query())
}

func backupRunsFilterFromQuery(q url.Values) BackupListFilter {
	filter := BackupListFilter{
		Status:    q.Get("status"),
		PageToken: q.Get("page_token"),
	}
	if v, err := strconv.ParseInt(q.Get("server_game_config_id"), 10, 64); err == nil {
		filter.ServerGameConfigID = v
	}
	if v, err := strconv.ParseInt(q.Get("volume_id"), 10, 64); err == nil {
		filter.VolumeID = v
	}
	if v, err := strconv.ParseInt(q.Get("backup_config_id"), 10, 64); err == nil {
		filter.BackupConfigID = v
	}
	return filter
}

// backupRunsFragmentData assembles pages.BackupRunsFragmentData from a
// ListBackups response plus the filter that produced it -- the filter
// round-trips back into BackupRunsFilterValues so the filter bar
// redisplays what was just submitted and so paging (nextPageQuery)
// carries it forward. listErr non-nil means the ListBackups call itself
// failed (resp is nil): the fragment renders an inline error alert instead
// of the table rather than the caller returning a bare 500.
func backupRunsFragmentData(resp *manmanpb.ListBackupsResponse, filter BackupListFilter, listErr error) pages.BackupRunsFragmentData {
	data := pages.BackupRunsFragmentData{
		Filter: backupRunsFilterValues(filter),
	}
	if listErr != nil {
		data.Err = "Failed to load backup runs. Try again."
		return data
	}
	if resp == nil {
		return data
	}
	data.Items = resp.Items
	data.NextPageToken = resp.NextPageToken
	return data
}

// backupConfigsFilterOptions resolves the "Backup configs" tab's filter bar
// name-based picker options (FR10, this task's Implementation-phase
// refinement of the raw ID inputs Scaffold shipped): Volume and GameConfig,
// both derived from the fleet-wide ListBackupConfigItems call
// (backupConfigItemOptions). A resolution failure degrades to empty option
// lists (logged as a WARNING), matching loadBackupFleet's degrade posture.
func (app *App) backupConfigsFilterOptions(ctx context.Context) pages.BackupConfigsFilterOptions {
	var options pages.BackupConfigsFilterOptions

	items, err := app.grpc.ListBackupConfigItems(ctx)
	if err != nil {
		log.Printf("WARNING: backups: failed to list backup configs for filter options: %v", err)
		return options
	}
	options.Volumes, options.GameConfigs, _ = backupConfigItemOptions(items)
	sortSelectOptions(options.Volumes)
	sortSelectOptions(options.GameConfigs)
	return options
}

// backupConfigItemOptions builds Volume, GameConfig and BackupConfig
// name-based picker options from a fleet-wide BackupConfigListItem slice,
// deduplicating Volume/GameConfig by ID, for backupConfigsFilterOptions
// (Volume/GameConfig pickers).
func backupConfigItemOptions(items []*manmanpb.BackupConfigListItem) (volumes, gameConfigs, backupConfigs []components.SelectOption) {
	seenVolumes := make(map[int64]bool, len(items))
	seenGameConfigs := make(map[int64]bool, len(items))
	for _, item := range items {
		if item.Config == nil {
			continue
		}
		backupConfigs = append(backupConfigs, components.SelectOption{
			Value: strconv.FormatInt(item.Config.BackupConfigId, 10),
			Label: fmt.Sprintf("%s / %s", item.GameConfigName, item.VolumeName),
		})
		if !seenVolumes[item.Config.VolumeId] {
			seenVolumes[item.Config.VolumeId] = true
			volumes = append(volumes, components.SelectOption{
				Value: strconv.FormatInt(item.Config.VolumeId, 10),
				Label: fmt.Sprintf("%s (%s)", item.VolumeName, item.GameConfigName),
			})
		}
		if !seenGameConfigs[item.GameConfigId] {
			seenGameConfigs[item.GameConfigId] = true
			gameConfigs = append(gameConfigs, components.SelectOption{
				Value: strconv.FormatInt(item.GameConfigId, 10),
				Label: fmt.Sprintf("%s / %s", item.GameName, item.GameConfigName),
			})
		}
	}
	return volumes, gameConfigs, backupConfigs
}

// sortSelectOptions orders a filter picker's options alphabetically by
// label so the dropdown is scannable regardless of the fleet-wide
// aggregation order (map iteration for SGCs, list order for BackupConfigs/
// volumes).
func sortSelectOptions(opts []components.SelectOption) {
	sort.Slice(opts, func(i, j int) bool { return opts[i].Label < opts[j].Label })
}

// backupRunsFilterValues renders BackupListFilter's int64 ID fields as
// strings for the filter bar's <input>s, with 0 (unset) becoming ""
// rather than the literal "0" -- an empty filter input, not a filter on
// ID 0.
func backupRunsFilterValues(filter BackupListFilter) pages.BackupRunsFilterValues {
	return pages.BackupRunsFilterValues{
		ServerGameConfigID: formatFilterID(filter.ServerGameConfigID),
		VolumeID:           formatFilterID(filter.VolumeID),
		BackupConfigID:     formatFilterID(filter.BackupConfigID),
		Status:             filter.Status,
	}
}

func formatFilterID(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

// handleBackupTriggerForm serves "/backups/trigger-form" (task #2813, FR5):
// the "Trigger backup" Blade's own lazy hx-get on open
// (BackupTriggerFormPlaceholder), and the BackupConfig picker's onchange
// re-fetch once an operator selects one. Both cases render the same
// pages.BackupTriggerForm, built by buildBackupTriggerFormData -- the only
// difference is whether a backup_config_id query param is present.
func (app *App) handleBackupTriggerForm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()
	data, err := app.buildBackupTriggerFormData(ctx, r.URL.Query().Get("backup_config_id"), 0, "")
	if err != nil {
		log.Printf("ERROR: backups: failed to build trigger form: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	if err := pages.BackupTriggerForm(data).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render trigger form: %v", err)
	}
}

// handleBackupTrigger serves "POST /backups/trigger" (task #2813, FR5): the
// fleet-wide entry point to the existing TriggerBackup RPC
// (manmanv2/api/handlers/backup_config.go) -- a well-formed request with
// both ids calls it and re-renders the form with the outcome; a
// malformed/missing id is rejected before ever calling the RPC (400).
//
// Every outcome, success or failure, responds 200 with the form re-derived
// from the submitted backup_config_id (same shape buildDeploymentRowData's
// callers use elsewhere in this UI: never an assumed-success render).
// A successful trigger additionally writes an out-of-band refresh of the
// fleet run list (pages.BackupRunsPanelOOB) after the primary response, so
// the new "pending" row appears on the underlying "/backups" page without
// it ever being re-fetched or navigated (FR10's Blade contract).
func (app *App) handleBackupTrigger(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	sgcID, sgcErr := strconv.ParseInt(r.FormValue("server_game_config_id"), 10, 64)
	backupConfigID, bcErr := strconv.ParseInt(r.FormValue("backup_config_id"), 10, 64)
	if sgcErr != nil || bcErr != nil || sgcID <= 0 || backupConfigID <= 0 {
		http.Error(w, "server_game_config_id and backup_config_id are required", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	if r.FormValue("from") == pages.BackupRunsFrom {
		app.triggerBackupFromRuns(w, r, sgcID, backupConfigID)
		return
	}
	if r.FormValue("from") == pages.BackupSchedulesFrom {
		app.triggerBackupFromSchedules(w, r, sgcID, backupConfigID)
		return
	}
	var successID int64
	var triggerErr string
	backupID, err := app.grpc.TriggerBackup(ctx, sgcID, backupConfigID)
	if err != nil {
		log.Printf("ERROR: backups: failed to trigger backup for deployment %d, backup config %d: %v", sgcID, backupConfigID, err)
		triggerErr = backupTriggerErrorMessage(err)
	} else {
		successID = backupID
	}

	formData, err := app.buildBackupTriggerFormData(ctx, strconv.FormatInt(backupConfigID, 10), successID, triggerErr)
	if err != nil {
		log.Printf("ERROR: backups: failed to rebuild trigger form: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	if err := pages.BackupTriggerForm(formData).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render trigger form: %v", err)
		return
	}

	if successID > 0 {
		resp, listErr := app.grpc.ListBackups(ctx, BackupListFilter{})
		if listErr != nil {
			log.Printf("WARNING: backups: failed to refresh fleet run list after trigger: %v", listErr)
		}
		oobData := backupRunsFragmentData(resp, BackupListFilter{}, listErr)
		if err := pages.BackupRunsPanelOOB(oobData).Render(ctx, w); err != nil {
			log.Printf("ERROR: backups: failed to render fleet run list refresh: %v", err)
		}
	}
}

// triggerBackupFromRuns answers the runs tab's Back up now and Retry: on
// success a toast plus the refreshed run list (keeping the view's filters and
// open run, so the new pending row appears in place); on failure an error
// toast with nothing swapped.
func (app *App) triggerBackupFromRuns(w http.ResponseWriter, r *http.Request, sgcID, backupConfigID int64) {
	ctx := r.Context()
	backupID, err := app.grpc.TriggerBackup(ctx, sgcID, backupConfigID)
	if err != nil {
		log.Printf("ERROR: backups: failed to trigger backup for deployment %d, backup config %d: %v", sgcID, backupConfigID, err)
		code := http.StatusInternalServerError
		if c := status.Code(err); c == codes.FailedPrecondition || c == codes.NotFound {
			code = http.StatusConflict
		}
		writeHTMXError(w, r, code, backupTriggerErrorMessage(err))
		return
	}
	log.Printf("INFO: backups: triggered backup %d for deployment %d", backupID, sgcID)

	var selectedID int64
	if u, err := url.Parse(r.Referer()); err == nil {
		selectedID = selectedRunFromQuery(u.Query())
	}
	data := app.backupRunsFragment(ctx, backupRunsFilterFromReferer(r), selectedID)
	setToast(w, toastSuccess, "Backup started.")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.BackupRunsFragment(data).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render run list after trigger: %v", err)
	}
}

// triggerBackupFromSchedules answers Back up now on the Schedules tab, which
// has no run list to refresh: a toast, or without htmx a redirect to the runs.
func (app *App) triggerBackupFromSchedules(w http.ResponseWriter, r *http.Request, sgcID, backupConfigID int64) {
	backupID, err := app.grpc.TriggerBackup(r.Context(), sgcID, backupConfigID)
	if err != nil {
		log.Printf("ERROR: backups: failed to trigger backup for deployment %d, backup config %d: %v", sgcID, backupConfigID, err)
		code := http.StatusInternalServerError
		if c := status.Code(err); c == codes.FailedPrecondition || c == codes.NotFound {
			code = http.StatusConflict
		}
		writeHTMXError(w, r, code, backupTriggerErrorMessage(err))
		return
	}
	log.Printf("INFO: backups: triggered backup %d for deployment %d", backupID, sgcID)
	if !isHTMXRequest(r) {
		http.Redirect(w, r, components.BackupsURL(), http.StatusSeeOther)
		return
	}
	setToast(w, toastSuccess, "Backup started.")
	w.WriteHeader(http.StatusNoContent)
}

// buildBackupTriggerFormData assembles pages.BackupTriggerFormData: the
// fleet-wide BackupConfig list (#2810's ListBackupConfigItems) always, and
// -- once backupConfigIDStr names a real BackupConfig -- the deployments
// (SGCs) eligible for it, i.e. every SGC whose GameConfigId matches that
// BackupConfig's own game config (BackupConfigListItem.GameConfigId). Reuses
// resolveFleetWideActivitySet (handlers_activity.go) for the SGC/server
// join rather than re-deriving it, matching loadBackupFleet's own fleet-wide
// SGC posture.
func (app *App) buildBackupTriggerFormData(ctx context.Context, backupConfigIDStr string, successBackupID int64, triggerErr string) (pages.BackupTriggerFormData, error) {
	items, err := app.grpc.ListBackupConfigItems(ctx)
	if err != nil {
		return pages.BackupTriggerFormData{}, fmt.Errorf("failed to list backup configs: %w", err)
	}

	data := pages.BackupTriggerFormData{
		SelectedBackupConfigID: backupConfigIDStr,
		SuccessBackupID:        successBackupID,
		Err:                    triggerErr,
	}

	itemByBackupConfigID := make(map[int64]*manmanpb.BackupConfigListItem, len(items))
	for _, item := range items {
		if item.Config == nil {
			continue
		}
		itemByBackupConfigID[item.Config.BackupConfigId] = item
		data.BackupConfigs = append(data.BackupConfigs, components.SelectOption{
			Value: strconv.FormatInt(item.Config.BackupConfigId, 10),
			Label: fmt.Sprintf("%s / %s", item.GameConfigName, item.VolumeName),
		})
	}
	sortSelectOptions(data.BackupConfigs)

	backupConfigID, parseErr := strconv.ParseInt(backupConfigIDStr, 10, 64)
	if parseErr != nil || backupConfigID <= 0 {
		return data, nil
	}
	selected, ok := itemByBackupConfigID[backupConfigID]
	if !ok {
		return data, nil
	}

	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("WARNING: backups: failed to list servers for trigger picker: %v", err)
		return data, nil
	}
	sgcByID, serverByID := app.resolveFleetWideActivitySet(ctx, servers)
	for _, sgc := range sgcByID {
		if sgc.GameConfigId != selected.GameConfigId {
			continue
		}
		server := serverByID[sgc.ServerId]
		if server == nil {
			continue
		}
		data.ServerGameConfigs = append(data.ServerGameConfigs, components.SelectOption{
			Value: strconv.FormatInt(sgc.ServerGameConfigId, 10),
			Label: fmt.Sprintf("%s / %s", server.Name, selected.GameConfigName),
		})
	}
	sortSelectOptions(data.ServerGameConfigs)
	return data, nil
}

// backupTriggerErrorMessage turns a TriggerBackup error into a
// human-readable inline message (FR5's "readable inline message, not a
// generic 500" requirement) rather than leaking raw gRPC status text.
// FailedPrecondition's "no session found for SGC"
// (api/handlers/backup_config.go) is the common, expected case -- an
// operator picked a deployment with nothing currently running -- and gets
// its own actionable, deployment-first wording (NFR2); any other
// FailedPrecondition/NotFound still surfaces the API's own message rather
// than a generic fallback, since those are already server-authored
// sentences, not raw transport text.
func backupTriggerErrorMessage(err error) string {
	st, ok := status.FromError(err)
	if !ok {
		return "Failed to trigger backup. Try again."
	}
	switch st.Code() {
	case codes.FailedPrecondition:
		if strings.Contains(st.Message(), "no session found for SGC") {
			return "No running session for this deployment -- start it before triggering a backup."
		}
		return st.Message()
	case codes.NotFound:
		return st.Message()
	default:
		return "Failed to trigger backup. Try again."
	}
}

// handleBackupConfigActionsRoute dispatches the "/backups/configs/" subtree
// (task #2817, FR12-FR15) between this task's four routes: "GET
// .../{id}/actions" (list), "POST .../{id}/actions/add",
// "POST .../{id}/actions/remove", and "POST .../{id}/actions/reorder".
// net/http.ServeMux's exact-match "/backups/configs" (#2816's
// handleBackupConfigsFragment) stays a separate registration and is never
// reached through this subtree, matching handleBackupRunRoute's own
// exact-vs-subtree split for "/backups/runs" above.
func (app *App) handleBackupConfigActionsRoute(w http.ResponseWriter, r *http.Request) {
	// "/backups/configs/{backup_config_id}/actions[/add|remove|reorder]"
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[3] != "actions" {
		http.NotFound(w, r)
		return
	}
	backupConfigID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || backupConfigID <= 0 {
		http.NotFound(w, r)
		return
	}

	switch {
	case len(parts) == 4:
		app.handleBackupConfigActionsList(w, r, backupConfigID)
	case len(parts) == 5 && parts[4] == "add":
		app.handleBackupConfigActionAdd(w, r, backupConfigID)
	case len(parts) == 5 && parts[4] == "remove":
		app.handleBackupConfigActionRemove(w, r, backupConfigID)
	case len(parts) == 5 && parts[4] == "reorder":
		app.handleBackupConfigActionsReorder(w, r, backupConfigID)
	default:
		http.NotFound(w, r)
	}
}

// handleBackupConfigActionsList serves "GET /backups/configs/{id}/actions"
// (FR12): the Actions Blade's own lazy hx-get on open
// (pages.BackupConfigActionsPlaceholder), rendering the ordered pre-backup
// Action list plus the "add" picker's available-Actions options.
func (app *App) handleBackupConfigActionsList(w http.ResponseWriter, r *http.Request, backupConfigID int64) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	app.renderBackupConfigActionsPanel(w, r, backupConfigID, "")
}

// handleBackupConfigActionAdd serves "POST /backups/configs/{id}/actions/add"
// (FR13): attaches an existing Action at a chosen position. Every outcome
// re-fetches and re-renders the panel from the server via
// renderBackupConfigActionsPanel (never optimistic local state) so the
// displayed order always matches what AddBackupConfigAction actually
// committed.
func (app *App) handleBackupConfigActionAdd(w http.ResponseWriter, r *http.Request, backupConfigID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()

	actionID, actionErr := strconv.ParseInt(r.FormValue("action_id"), 10, 64)
	displayOrder, orderErr := strconv.ParseInt(r.FormValue("display_order"), 10, 32)
	var mutateErr string
	if actionErr != nil || orderErr != nil || actionID <= 0 {
		mutateErr = "Select an Action and a valid position."
	} else if err := app.grpc.AddBackupConfigAction(ctx, backupConfigID, actionID, int32(displayOrder)); err != nil {
		log.Printf("ERROR: backups: failed to add action %d to backup config %d: %v", actionID, backupConfigID, err)
		mutateErr = backupConfigActionErrorMessage(err, "Failed to add action. Try again.")
	}

	app.renderBackupConfigActionsPanel(w, r, backupConfigID, mutateErr)
}

// handleBackupConfigActionRemove serves
// "POST /backups/configs/{id}/actions/remove" (FR14) -- detaches one
// Action; the underlying RPC never touches the Action definition itself
// (FR11, C30).
func (app *App) handleBackupConfigActionRemove(w http.ResponseWriter, r *http.Request, backupConfigID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()

	actionID, err := strconv.ParseInt(r.FormValue("action_id"), 10, 64)
	var mutateErr string
	if err != nil || actionID <= 0 {
		mutateErr = "Missing action to remove."
	} else if err := app.grpc.RemoveBackupConfigAction(ctx, backupConfigID, actionID); err != nil {
		log.Printf("ERROR: backups: failed to remove action %d from backup config %d: %v", actionID, backupConfigID, err)
		mutateErr = backupConfigActionErrorMessage(err, "Failed to remove action. Try again.")
	}

	app.renderBackupConfigActionsPanel(w, r, backupConfigID, mutateErr)
}

// handleBackupConfigActionsReorder serves
// "POST /backups/configs/{id}/actions/reorder" (FR15): submits the full
// desired order as action_ids form values (repeated, or one comma-joined
// value as hx-vals sends it) -- each move-up/move-down control in
// pages.backupConfigActionRow POSTs the entire resulting order (an
// explicit, keyboard-accessible control, not a drag-only interaction),
// never a partial swap instruction the server would have to interpret.
func (app *App) handleBackupConfigActionsReorder(w http.ResponseWriter, r *http.Request, backupConfigID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()

	actionIDs := make([]int64, 0, len(r.Form["action_ids"]))
	var mutateErr string
	for _, value := range r.Form["action_ids"] {
		for _, raw := range strings.Split(value, ",") {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				mutateErr = "Invalid reorder request."
				break
			}
			actionIDs = append(actionIDs, id)
		}
		if mutateErr != "" {
			break
		}
	}
	if mutateErr == "" {
		if err := app.grpc.ReorderBackupConfigActions(ctx, backupConfigID, actionIDs); err != nil {
			log.Printf("ERROR: backups: failed to reorder actions for backup config %d: %v", backupConfigID, err)
			mutateErr = backupConfigActionErrorMessage(err, "Failed to reorder actions. Try again.")
		}
	}

	app.renderBackupConfigActionsPanel(w, r, backupConfigID, mutateErr)
}

// renderBackupConfigActionsPanel re-fetches a BackupConfig's Actions panel
// data fresh from the server and renders it -- the one path the list
// handler and every mutation handler above share, so the displayed order
// after every request (including the very first) comes from a real list
// call, never optimistic local state (this task's "re-render from a fresh
// list call" requirement).
func (app *App) renderBackupConfigActionsPanel(w http.ResponseWriter, r *http.Request, backupConfigID int64, mutateErr string) {
	ctx := r.Context()
	data, err := app.buildBackupConfigActionsData(ctx, backupConfigID, mutateErr)
	if err != nil {
		log.Printf("ERROR: backups: failed to build actions panel for backup config %d: %v", backupConfigID, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if err := pages.BackupConfigActionsPanel(data).Render(ctx, w); err != nil {
		log.Printf("ERROR: backups: failed to render actions panel for backup config %d: %v", backupConfigID, err)
	}
}

// buildBackupConfigActionsData assembles pages.BackupConfigActionsData: the
// BackupConfig's current ordered Action attachments (ListBackupConfigActions)
// plus the "add" picker's available-Actions options -- every Action usable
// at the BackupConfig's owning GameConfig (local + inherited from its Game,
// as the config actions editor lists them) that is not
// already attached. A resolution failure on the owning GameConfig/Game
// degrades to an empty picker (logged as a WARNING) rather than failing the
// whole panel -- the attached-Action list itself, this panel's primary
// content, comes from a separate call that has already succeeded or failed
// on its own by the time this runs.
func (app *App) buildBackupConfigActionsData(ctx context.Context, backupConfigID int64, mutateErr string) (pages.BackupConfigActionsData, error) {
	items, err := app.grpc.ListBackupConfigActions(ctx, backupConfigID)
	if err != nil {
		return pages.BackupConfigActionsData{}, fmt.Errorf("failed to list backup config actions: %w", err)
	}

	data := pages.BackupConfigActionsData{
		BackupConfigID: backupConfigID,
		Items:          items,
		Err:            mutateErr,
	}

	attached := make(map[int64]bool, len(items))
	for _, item := range items {
		attached[item.ActionId] = true
	}

	configItem, ok, err := app.findBackupConfigItem(ctx, backupConfigID)
	if err != nil {
		log.Printf("WARNING: backups: failed to list backup configs to resolve backup config %d's game config: %v", backupConfigID, err)
		return data, nil
	}
	if !ok {
		log.Printf("WARNING: backups: backup config %d not found while resolving its game config for the actions picker", backupConfigID)
		return data, nil
	}

	gameActions, gErr := app.grpc.ListActionDefinitions(ctx, &configItem.GameId, nil, nil)
	if gErr != nil {
		log.Printf("WARNING: backups: failed to list game-level actions for backup config %d: %v", backupConfigID, gErr)
	}
	configActions, cErr := app.grpc.ListActionDefinitions(ctx, nil, &configItem.GameConfigId, nil)
	if cErr != nil {
		log.Printf("WARNING: backups: failed to list config-level actions for backup config %d: %v", backupConfigID, cErr)
	}

	seen := make(map[int64]bool, len(gameActions)+len(configActions))
	for _, action := range append(gameActions, configActions...) {
		if attached[action.ActionId] || seen[action.ActionId] {
			continue
		}
		seen[action.ActionId] = true
		label := action.Label
		if label == "" {
			label = action.Name
		}
		data.AvailableActions = append(data.AvailableActions, components.SelectOption{
			Value: strconv.FormatInt(action.ActionId, 10),
			Label: label,
		})
	}
	sortSelectOptions(data.AvailableActions)

	return data, nil
}

// findBackupConfigItem finds one BackupConfig's fleet-wide list item (its
// volume/GameConfig/Game display context, #2809/#2811) by id -- reused here
// to resolve the owning GameConfig/Game the "add" picker's available-Actions
// options are scoped to, mirroring backupFleet.resolveRunNames' own
// linear-scan-over-ListBackupConfigItems posture rather than adding a new
// get-by-id RPC.
func (app *App) findBackupConfigItem(ctx context.Context, backupConfigID int64) (*manmanpb.BackupConfigListItem, bool, error) {
	items, err := app.grpc.ListBackupConfigItems(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, item := range items {
		if item.Config != nil && item.Config.BackupConfigId == backupConfigID {
			return item, true, nil
		}
	}
	return nil, false, nil
}

// backupConfigActionErrorMessage turns an add/remove/reorder error into a
// human-readable inline message rather than leaking raw gRPC status text --
// InvalidArgument (e.g. ReorderBackupConfigActions' own action-set-mismatch
// guard, api/handlers/backup_config.go) is the one expected/actionable case
// and surfaces the API's own message; anything else falls back to a generic
// retry prompt, mirroring backupTriggerErrorMessage's own posture just
// above.
func backupConfigActionErrorMessage(err error, fallback string) string {
	st, ok := status.FromError(err)
	if !ok {
		return fallback
	}
	if st.Code() == codes.InvalidArgument {
		return st.Message()
	}
	return fallback
}
