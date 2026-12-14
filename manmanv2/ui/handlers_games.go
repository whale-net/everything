package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// GameDetailPageData holds data for game detail page
type GameDetailPageData struct {
	Title       string
	Active      string
	User        *htmxauth.UserInfo
	Game        *manmanpb.Game
	Configs     []*manmanpb.GameConfig
	SgcCounts   map[int64]int
	PathPresets []*manmanpb.GameAddonPathPreset
	Volumes     map[int64]*manmanpb.GameConfigVolume // volumeID -> Volume for preset lookup
}

// GameFormData holds data for create/edit game form
type GameFormData struct {
	Game *manmanpb.Game
	Edit bool
	Title string
	Active string
	User *htmxauth.UserInfo
}

// handleGames renders the Games page's flat list (root plan #2266, task
// #2270 -- FR4, FR5, NFR7, WD1, WD6).
//
// Data assembly is a constant number (five) of fleet-wide list calls --
// games, game configs, deployments (server game configs), servers, and
// live sessions -- joined in the UI. NFR7 requires this count not grow
// with the number of games, configs, or deployments rendered: no call is
// issued inside a per-game or per-deployment loop, and expanding a row
// client-side (FR4, in games.templ) issues no additional request.
//
// The join: a deployment's game_config_id resolves to a GameConfig,
// whose game_id resolves to a Game (ServerGameConfig itself carries no
// game_id -- see the ground-truth table on issue #2270). Run-state and
// connect-address are then rolled up per game from that game's
// deployments, using components.ComputeDeploymentStatus /
// components.LatestSession / components.BuildConnectAddressView --
// never ServerGameConfig.status, which is the unrelated active/inactive
// lifecycle flag (FR5).
//
// Each game's expanded-row Daily Ops Overview panel is also built from
// this same in-memory join: per-deployment status, uptime, connect, and
// Start/Stop/Restart availability reuse buildGameDeploymentOverview, the
// same helper the detail page's Overview tab (buildGameOverviewData) calls,
// so the two surfaces cannot drift on the same deployment's state.
func (app *App) handleGames(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	ctx := r.Context()

	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		log.Printf("Error fetching games: %v", err)
		http.Error(w, "Failed to fetch games", http.StatusInternalServerError)
		return
	}

	// 0 = no game_id / server_id filter, i.e. fleet-wide (see
	// ListGameConfigsRequest.game_id / ListServerGameConfigsRequest.server_id
	// doc comments in manmanv2/protos/api_messages_game.proto and
	// messages.proto; the same 0-means-all convention handleGameDetail
	// already relies on for SGC counts).
	configs, err := app.grpc.ListGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("Warning: failed to fetch game configs: %v", err)
		configs = nil
	}
	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("Warning: failed to fetch deployments: %v", err)
		deployments = nil
	}
	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("Warning: failed to fetch servers: %v", err)
		servers = nil
	}
	// liveOnly=false (task #2272): the collapsed row's rollup only ever
	// needed a deployment's *live* session, but the expanded row's
	// Deployments section (FR6) must feed components.ComputeDeploymentActions
	// the same way buildDeploymentRowData does on /sessions -- which means
	// knowing the latest session even for a stopped/crashed/lost deployment,
	// not just a currently-live one, so Start/Restart availability doesn't
	// silently go blank for every non-running row. Same call, same count
	// (NFR7): only the filter argument changed, not the number of fleet-wide
	// calls handleGames makes.
	sessions, err := app.grpc.ListSessions(ctx, false)
	if err != nil {
		log.Printf("Warning: failed to fetch sessions: %v", err)
		sessions = nil
	}

	// FR12/#1735, verified present here by task #2372 (M6 navigation/
	// disposition, FR17's retained-capability clause -- the restart-state
	// badge must survive /sessions's retirement, and this fleet-wide render
	// had never actually populated it despite pages.DeploymentRowInner
	// already knowing how to render it): one batched ListPendingRestarts RPC
	// for every deployment on the page, not a per-row call -- same shape as
	// the retired handleSessions and buildDeploymentRowData
	// (handlers_deployment_actions.go). A failure here must not fail the
	// page; rows just render without the restart badge (same degradation
	// posture as every other optional fetch above).
	sgcIDs := make([]int64, len(deployments))
	for i, d := range deployments {
		sgcIDs[i] = d.GetServerGameConfigId()
	}
	restartStates, err := app.grpc.ListPendingRestarts(ctx, sgcIDs)
	if err != nil {
		log.Printf("Warning: failed to list pending restarts: %v", err)
		restartStates = nil
	}

	// expand (spec amendment A1, migration task): an entry-point hint,
	// not persisted page state. Absent, non-numeric, or stale (no
	// matching game) all resolve to 0 / "expand nothing" and are never
	// an error -- gameRowExpanded in games.templ does the stale check.
	expandGameID, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("expand")), 10, 64)

	rows := buildGameRows(games, configs, deployments, servers, sessions, restartStates)

	breadcrumbs := []components.Breadcrumb{
		{Label: "Games", URL: "/games"},
	}

	layoutData, err := app.buildTemplLayoutData(r, "Games", "Games", user, breadcrumbs)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	data := pages.GamesPageData{
		Layout:       layoutData,
		Games:        rows,
		ExpandGameID: expandGameID,
	}

	if err := RenderTempl(w, r, "Games", pages.Games(data)); err != nil {
		log.Printf("Error rendering template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// buildGameRows performs the UI-side join (NFR7) from the five fleet-wide
// list results into one pages.GameRow per game. It issues no RPCs itself
// -- all data is already in memory -- so it can be exercised directly by
// tests without a fake gRPC client.
//
// ServerGameConfig carries no game_id (only GameConfig does), so a
// deployment resolves to a game via its game_config_id -> GameConfig.game_id.
// A deployment whose game_config_id has no matching GameConfig (e.g. the
// config was deleted after the deployment was created) is skipped -- it
// cannot be attributed to any game.
//
// The Configurations table and Workshop Libraries panel are no longer
// part of this join: they render on GameDetail now, reached via the Games
// list row's "View More" link, so a game's ListGameConfigs result still
// feeds configByID below (deployment -> game resolution) but no longer
// backs a per-row Configs field.
//
// Each row's expanded panel is the Daily Ops Overview (pages.GameOverview),
// built per deployment via buildGameDeploymentOverview -- the same helper
// buildGameOverviewData uses for the detail page's Overview tab -- so the
// two surfaces cannot independently disagree about a deployment's state.
// No RPC backs this: buildGameDeploymentOverview only reads the maps this
// function already built from the five fleet-wide calls above.
func buildGameRows(
	games []*manmanpb.Game,
	configs []*manmanpb.GameConfig,
	deployments []*manmanpb.ServerGameConfig,
	servers []*manmanpb.Server,
	sessions []*manmanpb.Session,
	restartStates map[int64]*manmanpb.PendingRestartState,
) []pages.GameRow {
	configByID := make(map[int64]*manmanpb.GameConfig, len(configs))
	for _, c := range configs {
		configByID[c.GetConfigId()] = c
	}

	serverByID := make(map[int64]*manmanpb.Server, len(servers))
	for _, s := range servers {
		serverByID[s.GetServerId()] = s
	}

	sessionsBySGC := make(map[int64][]*manmanpb.Session, len(sessions))
	for _, s := range sessions {
		sgcID := s.GetServerGameConfigId()
		sessionsBySGC[sgcID] = append(sessionsBySGC[sgcID], s)
	}

	deploymentsByGame := make(map[int64][]*manmanpb.ServerGameConfig)
	for _, d := range deployments {
		cfg, ok := configByID[d.GetGameConfigId()]
		if !ok {
			continue
		}
		gameID := cfg.GetGameId()
		deploymentsByGame[gameID] = append(deploymentsByGame[gameID], d)
	}

	rows := make([]pages.GameRow, 0, len(games))
	for _, game := range games {
		gameDeployments := deploymentsByGame[game.GetGameId()]
		// Sorted so connect-address selection below (first running
		// deployment with a resolvable address) is deterministic
		// regardless of the RPC's own return order.
		sort.Slice(gameDeployments, func(i, j int) bool {
			return gameDeployments[i].GetServerGameConfigId() < gameDeployments[j].GetServerGameConfigId()
		})

		runState := components.DeploymentStopped
		connect := components.ConnectAddressView{Unavailable: true}
		depOverviews := make([]pages.GameDeploymentOverview, 0, len(gameDeployments))
		for _, d := range gameDeployments {
			latest := components.LatestSession(sessionsBySGC[d.GetServerGameConfigId()])
			server := serverByID[d.GetServerId()]
			cfg := configByID[d.GetGameConfigId()]

			if components.ComputeDeploymentStatus(latest) == components.DeploymentRunning {
				runState = components.DeploymentRunning
				if connect.Unavailable {
					if view := components.BuildConnectAddressView(server.GetHostPublicAddress(), d.GetPortBindings()); !view.Unavailable {
						connect = view
					}
				}
			}

			depOverviews = append(depOverviews, buildGameDeploymentOverview(game.GetGameId(), cfg, server, d, latest, restartStates[d.GetServerGameConfigId()]))
		}

		rows = append(rows, pages.GameRow{
			GameID:   game.GetGameId(),
			Name:     game.GetName(),
			RunState: runState,
			Connect:  connect,
			Overview: pages.GameOverviewData{
				GameID:      game.GetGameId(),
				Deployments: depOverviews,
			},
		})
	}

	// Deterministic sort (task #2270): by name, tie-broken by game_id, so
	// two operators loading the page see the same order regardless of
	// ListGames' own return order.
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].GameID < rows[j].GameID
	})

	return rows
}

// buildGameDeploymentRow builds one row of GameDetail's Advanced tab
// Deployments & Rebuilds table (the Games list row uses
// buildGameDeploymentOverview instead -- see buildGameRows).
// Row.Actions/Row.LatestSession/Row.SGCStatus/Row.LiveSession are exactly
// the fields pages.DeploymentRow /
// DeploymentRowInner (#1627) already know how to render Start/Stop/Restart
// availability and the session-status badge from -- components.
// ComputeDeploymentActions(latest) is called here directly (the same
// function buildDeploymentRowData calls on /sessions), not re-derived, so
// the two surfaces cannot independently disagree about a control's
// availability for the same deployment state (FR6's anti-drift
// requirement). Everything else on GameDeploymentRow (Connect, LogsURL,
// ActionsURL, and DisplayName's "config on server" naming, FR2) is
// additive to that reused derivation, never a substitute for it.
//
// liveSession mirrors the server-side live_only filter
// (manmanv2/api/repository/postgres/session.go: status IN pending,
// starting, running, stopping) so DeploymentRowInner's "View Console"
// column renders the same way it would from a dedicated getLiveSession
// call, without a second RPC.
//
// restartState is this deployment's entry (if any) from the caller's one
// batched ListPendingRestarts call -- Row.RestartState feeds
// DeploymentRowInner's components.RestartBadge exactly like
// buildDeploymentRowData does, so the badge (FR17's retained-capability
// requirement) renders on the Advanced tab too, not just on the #1628
// poll/action-endpoint path.
func buildGameDeploymentRow(game *manmanpb.Game, cfg *manmanpb.GameConfig, server *manmanpb.Server, d *manmanpb.ServerGameConfig, latest *manmanpb.Session, restartState *manmanpb.PendingRestartState) pages.GameDeploymentRow {
	serverName := server.GetName()
	if serverName == "" {
		serverName = fmt.Sprintf("server %d", d.GetServerId())
	}
	configName := cfg.GetName()
	if configName == "" {
		configName = fmt.Sprintf("config %d", d.GetGameConfigId())
	}
	// "<config> on <server>" (FR2): this is the deployment's display name,
	// distinct from buildDeploymentRowData's "<config> (<game>)" format on
	// /sessions -- the game is already the context this row renders inside,
	// so naming repeats the game here instead of the server would be
	// redundant and less useful than knowing which server it's on.
	displayName := fmt.Sprintf("%s on %s", configName, serverName)

	var liveSession *manmanpb.Session
	if latest != nil && (latest.GetStatus() == "running" || components.IsTransientStatus(latest.GetStatus())) {
		liveSession = latest
	}

	var logsURL string
	if latest != nil {
		logsURL = fmt.Sprintf("/sessions/%d", latest.GetSessionId())
	}

	return pages.GameDeploymentRow{
		Row: pages.DeploymentRowData{
			ServerGameConfigID: d.GetServerGameConfigId(),
			DisplayName:        displayName,
			SGCStatus:          d.GetStatus(),
			LatestSession:      latest,
			LiveSession:        liveSession,
			Actions:            components.ComputeDeploymentActions(latest),
			RestartState:       restartState,
		},
		Connect: components.BuildConnectAddressView(server.GetHostPublicAddress(), d.GetPortBindings()),
		LogsURL: logsURL,
		// The config-level actions editor: there is no deployment-level
		// actions page, so this links to the config's, which also shows
		// the inherited game-level actions.
		ActionsURL: fmt.Sprintf("/games/%d/configs/%d/actions", game.GetGameId(), cfg.GetConfigId()),
	}
}

func (app *App) handleGameNew(w http.ResponseWriter, r *http.Request) {
	app.renderGameFormPage(w, r, pages.GameFormFromGame(nil))
}

// renderGameFormPage renders the create or edit game form in the workspace.
func (app *App) renderGameFormPage(w http.ResponseWriter, r *http.Request, form pages.GameFormData) {
	user := htmxauth.GetUser(r.Context())
	title := "New game"
	if form.Edit() {
		title = "Edit " + form.SavedName
	}
	layoutData, err := app.buildTemplLayoutData(r, title, "Games", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	form.Workspace = components.WorkspaceData{Layout: layoutData, Active: components.SectionGames}
	if err := RenderTempl(w, r, title, pages.GameFormPage(form)); err != nil {
		log.Printf("Error rendering template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// parseGameForm reads the posted game fields, returning the form as typed
// with any inline errors and the metadata to save.
func parseGameForm(r *http.Request, gameID int64, savedName string) (pages.GameFormData, *manmanpb.GameMetadata) {
	form := pages.GameFormData{
		GameID:     gameID,
		SavedName:  savedName,
		Name:       strings.TrimSpace(r.FormValue("name")),
		SteamAppID: strings.TrimSpace(r.FormValue("steam_app_id")),
		Genre:      strings.TrimSpace(r.FormValue("genre")),
		Publisher:  strings.TrimSpace(r.FormValue("publisher")),
		Tags:       r.FormValue("tags"),
		Errors:     map[string]string{},
	}
	if form.Name == "" {
		form.Errors["name"] = "Name the game."
	}
	var tagList []string
	for _, tag := range strings.Split(form.Tags, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tagList = append(tagList, tag)
		}
	}
	return form, &manmanpb.GameMetadata{Genre: form.Genre, Publisher: form.Publisher, Tags: tagList}
}

// redirectAfterGameSave sends the browser to the game's page.
func redirectAfterGameSave(w http.ResponseWriter, r *http.Request, gameID int64) {
	target := components.GamePageURL(gameID)
	if isHTMXRequest(r) {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (app *App) handleGameCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "The form could not be read. Your input is still on screen.")
		return
	}
	form, metadata := parseGameForm(r, 0, "")
	if len(form.Errors) > 0 {
		renderFormWithErrors(w, r, pages.GameForm(form), "")
		return
	}
	game, err := app.grpc.CreateGame(r.Context(), form.Name, form.SteamAppID, metadata)
	if err != nil {
		log.Printf("WARNING: create game %q: %v", form.Name, err)
		renderFormWithErrors(w, r, pages.GameForm(form), actionErrorMessage(err, "create this game"))
		return
	}
	log.Printf("INFO: created game %d (%s)", game.GetGameId(), game.GetName())
	setToast(w, toastSuccess, "Created "+game.GetName()+".")
	redirectAfterGameSave(w, r, game.GetGameId())
}

func (app *App) handleGameDetail(w http.ResponseWriter, r *http.Request) {
	// Extract game ID from URL path
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 2 {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}
	
	gameIDStr := pathParts[1]
	
	// Handle different sub-paths
	if len(pathParts) > 2 {
		// Sub-routes like /games/{id}/configs or /games/{id}/edit
		subPath := pathParts[2]
		switch subPath {
		case "edit":
			app.handleGameEdit(w, r, gameIDStr)
			return
		case "delete":
			app.handleGameDelete(w, r, gameIDStr)
			return
		case "actions":
			app.handleGameActions(w, r)
			return
		case "default-env":
			gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
			if err != nil {
				writeHTMXError(w, r, http.StatusBadRequest, "Invalid game ID")
				return
			}
			app.handleGameDefaultEnv(w, r, gameID)
			return
		case "overview":
			app.handleGameOverview(w, r, gameIDStr)
			return
		case "workshop-panel":
			// GET /games/{id}/workshop-panel (task #2367, FR8/FR9/FR10):
			// the lazily-fetched Workshop Libraries panel fragment -- see
			// gameWorkshopPlaceholder's doc comment in games.templ and
			// handlers_games_libraries.go.
			app.handleGameWorkshopPanel(w, r, gameIDStr)
			return
		case "presets":
			// Handle preset routes: /games/{id}/presets/create or /games/{id}/presets/{preset_id}/delete
			if len(pathParts) > 3 {
				if pathParts[3] == "create" {
					app.handleCreateAddonPathPreset(w, r)
					return
				} else if len(pathParts) > 4 && pathParts[4] == "delete" {
					app.handleDeleteAddonPathPreset(w, r)
					return
				}
			}
		case "configs":
			// Handle config routes
			if len(pathParts) > 3 {
				// /games/{id}/configs/{config_id}
				app.handleGameConfigDetail(w, r, gameIDStr, pathParts[3])
				return
			}
		}
	}
	
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}
	app.renderGamePage(w, r, gameID)
}

// handleGameEdit serves /games/{id}/edit: GET renders the edit form, POST
// saves it; a rejected save keeps the typed input.
func (app *App) handleGameEdit(w http.ResponseWriter, r *http.Request, gameIDStr string) {
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid game ID")
		return
	}
	ctx := r.Context()
	game, err := app.grpc.GetGame(ctx, gameID)
	if err != nil {
		log.Printf("WARNING: edit game %d: get game: %v", gameID, err)
		writeHTMXError(w, r, http.StatusNotFound, "This game no longer exists.")
		return
	}
	switch r.Method {
	case http.MethodGet:
		app.renderGameFormPage(w, r, pages.GameFormFromGame(game))
		return
	case http.MethodPost:
	default:
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "The form could not be read. Your input is still on screen.")
		return
	}
	form, metadata := parseGameForm(r, gameID, game.GetName())
	if len(form.Errors) > 0 {
		renderFormWithErrors(w, r, pages.GameForm(form), "")
		return
	}
	if _, err := app.grpc.UpdateGame(ctx, gameID, form.Name, form.SteamAppID, metadata); err != nil {
		log.Printf("WARNING: update game %d: %v", gameID, err)
		renderFormWithErrors(w, r, pages.GameForm(form), actionErrorMessage(err, "save this game"))
		return
	}
	log.Printf("INFO: updated game %d", gameID)
	setToast(w, toastSuccess, "Saved "+form.Name+".")
	redirectAfterGameSave(w, r, gameID)
}

// handleGameDelete deletes a game once the danger zone's acknowledgement
// is ticked.
func (app *App) handleGameDelete(w http.ResponseWriter, r *http.Request, gameIDStr string) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid game ID")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid form data")
		return
	}
	if r.Form.Get("acknowledge") != "1" {
		writeHTMXError(w, r, http.StatusBadRequest, "Tick the acknowledgement to delete this game.")
		return
	}
	if err := app.grpc.DeleteGame(r.Context(), gameID); err != nil {
		log.Printf("WARNING: delete game %d: %v", gameID, err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, "delete this game"))
		return
	}
	log.Printf("INFO: deleted game %d", gameID)
	setToast(w, toastSuccess, "Game deleted.")
	target := components.GamesTreeURL("")
	if isHTMXRequest(r) {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// GameConfigDetailPageData holds data for config detail page
type GameConfigDetailPageData struct {
	Title          string
	Active         string
	User           *htmxauth.UserInfo
	Game           *manmanpb.Game
	Config         *manmanpb.GameConfig
	Servers        []*manmanpb.Server
	Deployments    []ServerGameConfigView
	DeployError    string
	Volumes        []*manmanpb.GameConfigVolume
	BackupConfigs  []*BackupConfigsForVolume // backup configs grouped by volume
}

type ServerGameConfigView struct {
	Server *manmanpb.Server
	Config *manmanpb.ServerGameConfig
}

// GameConfigFormData holds data for create/edit config form
type GameConfigFormData struct {
	Game   *manmanpb.Game
	Config *manmanpb.GameConfig
	Edit   bool
	Title  string
	Active string
	User   *htmxauth.UserInfo
}

func (app *App) handleGameConfigDetail(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	
	// Handle sub-routes
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) > 4 {
		subPath := pathParts[4]
		switch subPath {
		case "edit":
			app.handleGameConfigEdit(w, r, gameIDStr, configIDStr)
			return
		case "deploy":
			app.handleGameConfigDeploy(w, r, gameIDStr, configIDStr)
			return
		case "duplicate":
			app.handleGameConfigDuplicate(w, r, gameIDStr, configIDStr)
			return
		case "update-env":
			app.handleGameConfigUpdateEnv(w, r, gameIDStr, configIDStr)
			return
		case "settings":
			// Config page settings editor; see handlers_config_page.go.
			app.handleConfigSettings(w, r, gameIDStr, configIDStr)
			return
		case "delete":
			app.handleGameConfigDelete(w, r, gameIDStr, configIDStr)
			return
		case "actions":
			app.handleConfigActions(w, r)
			return
		case "patches":
			// /games/{id}/configs/{config_id}/patches[/{strategy_id}]
			strategyIDStr := ""
			if len(pathParts) > 5 {
				strategyIDStr = pathParts[5]
			}
			app.handleConfigPatchesEditor(w, r, gameIDStr, configIDStr, strategyIDStr)
			return
		case "editor":
			// Config Editor blade (#2276, FR13): GET fetches the blade
			// fragment, POST validates and saves. See
			// handlers_config_editor.go.
			app.handleGameConfigEditor(w, r, gameIDStr, configIDStr)
			return
		case "volumes":
			// GET/POST on the bare path is the volumes editor; the retired
			// per-volume create/delete/backup-config routes redirect to it.
			if len(pathParts) > 5 {
				app.redirectToConfigVolumesEditor(w, r, gameIDStr, configIDStr)
				return
			}
			app.handleConfigVolumesEditor(w, r, gameIDStr, configIDStr)
			return
		case "libraries":
			// GC-level Workshop library routes (task #2367, FR8/FR9):
			//   GET  /games/{id}/configs/{config_id}/libraries/available
			//   POST /games/{id}/configs/{config_id}/libraries/add
			//   POST /games/{id}/configs/{config_id}/libraries/{library_id}/remove
			// See handlers_games_libraries.go.
			if len(pathParts) > 5 {
				sub := pathParts[5]
				if sub == "available" {
					app.handleGameConfigAvailableLibraries(w, r, gameIDStr, configIDStr)
					return
				}
				if sub == "add" {
					app.handleGameConfigLibraryAdd(w, r, gameIDStr, configIDStr)
					return
				}
				if len(pathParts) > 6 && pathParts[6] == "remove" {
					app.handleGameConfigLibraryRemove(w, r, gameIDStr, configIDStr, sub)
					return
				}
			}
		}
	}

	// Special handling for "new" config
	if configIDStr == "new" {
		app.handleGameConfigNew(w, r, gameIDStr)
		return
	}
	
	if configIDStr == "create" {
		app.handleGameConfigCreate(w, r, gameIDStr)
		return
	}
	
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}
	
	configID, err := strconv.ParseInt(configIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid config ID", http.StatusBadRequest)
		return
	}
	
	app.renderConfigPage(w, r, gameID, configID)
}

func (app *App) handleGameConfigDeploy(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	if r.Method != http.MethodPost {
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid game ID")
		return
	}

	configID, err := strconv.ParseInt(configIDStr, 10, 64)
	if err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid config ID")
		return
	}

	if err := r.ParseForm(); err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid form data")
		return
	}

	// The Games tree and the Config page keep the user in place and show
	// the outcome there.
	fromTree := isGamesTreeAction(r)
	fromConfigPage := r.FormValue("from") == "config-page"
	configSel := pages.TreeSelection{Kind: components.LevelConfig, ID: configID}

	serverIDStr := strings.TrimSpace(r.FormValue("server_id"))
	serverID, err := strconv.ParseInt(serverIDStr, 10, 64)
	if err != nil || serverID <= 0 {
		if fromConfigPage {
			writeHTMXError(w, r, http.StatusBadRequest, "Pick a server to deploy to.")
			return
		}
		if fromTree {
			app.renderGamesTreeWithSelection(w, r, configSel, "", "Pick a server to deploy to.")
			return
		}
		http.Error(w, "Missing or invalid server_id", http.StatusBadRequest)
		return
	}

	portBindings, err := parsePortBindingsJSON(r.FormValue("port_bindings_json"))
	if err != nil {
		if fromTree {
			app.renderGamesTreeWithSelection(w, r, configSel, "", err.Error())
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	sgc, err := app.grpc.DeployGameConfig(ctx, serverID, configID, portBindings)
	if fromConfigPage {
		app.finishConfigPageDeploy(w, r, gameID, configID, sgc, err)
		return
	}
	if fromTree {
		if err != nil {
			log.Printf("Error deploying game config %d to server %d from the games tree: %v", configID, serverID, err)
			app.renderGamesTreeWithSelection(w, r, configSel, "", "Deploy failed: "+grpcErrorMessage(err))
			return
		}
		log.Printf("INFO: game config %d deployed to server %d from the games tree (deployment %d)", configID, serverID, sgc.GetServerGameConfigId())
		app.renderGamesTreeWithSelection(w, r, pages.TreeSelection{Kind: components.LevelDeployment, ID: sgc.GetServerGameConfigId()}, "Deployed. Start it from here when you are ready.", "")
		return
	}
	if err != nil {
		log.Printf("Error deploying game config: %v", err)
		redirectURL := "/games/" + gameIDStr + "/configs/" + configIDStr + "?deploy_error=Failed%20to%20deploy%20config"
		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("HX-Redirect", redirectURL)
			w.WriteHeader(http.StatusOK)
		} else {
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
		}
		return
	}

	redirectURL := "/games/" + strconv.FormatInt(gameID, 10) + "/configs/" + strconv.FormatInt(configID, 10)
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
	} else {
		http.Redirect(w, r, redirectURL, http.StatusSeeOther)
	}
}

// handleGameConfigDuplicate copies a config's own fields (image, args,
// env, entrypoint, command) into a new config named "<name> copy". From the
// Games tree the workspace swaps back with the copy selected and a toast.
func (app *App) handleGameConfigDuplicate(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	if r.Method != http.MethodPost {
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid game ID")
		return
	}
	configID, err := strconv.ParseInt(configIDStr, 10, 64)
	if err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid config ID")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid form data")
		return
	}
	ctx := r.Context()
	src, err := app.grpc.GetGameConfig(ctx, configID)
	if err != nil {
		log.Printf("Error loading config %d to duplicate: %v", configID, err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, "duplicate this config"))
		return
	}
	copied, err := app.grpc.CreateGameConfig(ctx, duplicateConfigRequest(gameID, src))
	if err != nil {
		log.Printf("Error duplicating config %d: %v", configID, err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, "duplicate this config"))
		return
	}
	log.Printf("INFO: config %d duplicated as config %d", configID, copied.GetConfigId())
	notice := "Duplicated as " + copied.GetName() + ". Volumes, commands and mods stay on the original."
	if isGamesTreeAction(r) {
		app.renderGamesTreeWithSelection(w, r, pages.TreeSelection{Kind: components.LevelConfig, ID: copied.GetConfigId()}, notice, "")
		return
	}
	setToast(w, toastSuccess, notice)
	redirectURL := components.ConfigPageURL(gameID, copied.GetConfigId())
	if isHTMXRequest(r) {
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

// duplicateConfigRequest is the create request for a copy of src.
func duplicateConfigRequest(gameID int64, src *manmanpb.GameConfig) *manmanpb.CreateGameConfigRequest {
	env := make(map[string]string, len(src.GetEnvTemplate()))
	for k, v := range src.GetEnvTemplate() {
		env[k] = v
	}
	return &manmanpb.CreateGameConfigRequest{
		GameId:       gameID,
		Name:         src.GetName() + " copy",
		Image:        src.GetImage(),
		ArgsTemplate: src.GetArgsTemplate(),
		EnvTemplate:  env,
		Entrypoint:   append([]string(nil), src.GetEntrypoint()...),
		Command:      append([]string(nil), src.GetCommand()...),
	}
}

// parsePortBindingsJSON parses a JSON array of {container_port, host_port, protocol}
// objects submitted via a hidden form field into PortBinding protos.
func parsePortBindingsJSON(raw string) ([]*manmanpb.PortBinding, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	var entries []struct {
		ContainerPort int32  `json:"container_port"`
		HostPort      int32  `json:"host_port"`
		Protocol      string `json:"protocol"`
	}
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, fmt.Errorf("invalid port bindings: %w", err)
	}

	bindings := make([]*manmanpb.PortBinding, 0, len(entries))
	for _, e := range entries {
		if e.ContainerPort <= 0 || e.ContainerPort > 65535 {
			return nil, fmt.Errorf("invalid container port: %d", e.ContainerPort)
		}
		if e.HostPort <= 0 || e.HostPort > 65535 {
			return nil, fmt.Errorf("invalid host port: %d", e.HostPort)
		}
		protocol := strings.ToUpper(strings.TrimSpace(e.Protocol))
		if protocol != "TCP" && protocol != "UDP" {
			return nil, fmt.Errorf("invalid protocol: %q", e.Protocol)
		}
		bindings = append(bindings, &manmanpb.PortBinding{
			ContainerPort: e.ContainerPort,
			HostPort:      e.HostPort,
			Protocol:      protocol,
		})
	}
	return bindings, nil
}

func (app *App) handleGameConfigNew(w http.ResponseWriter, r *http.Request, gameIDStr string) {
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}
	
	ctx := r.Context()
	
	game, err := app.grpc.GetGame(ctx, gameID)
	if err != nil {
		log.Printf("Error fetching game: %v", err)
		http.Error(w, "Game not found", http.StatusNotFound)
		return
	}
	
	user := htmxauth.GetUser(r.Context())

	breadcrumbs := []components.Breadcrumb{
		{Label: "Games", URL: "/games"},
		{Label: game.Name, URL: fmt.Sprintf("/games/%d", game.GameId)},
		{Label: "Create Config", URL: ""},
	}

	layoutData, err := app.buildTemplLayoutData(r, "Create Configuration", "Games", user, breadcrumbs)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if err := RenderTempl(w, r, "Create Configuration", pages.ConfigForm(layoutData, game, nil, false)); err != nil {
		log.Printf("Error rendering template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (app *App) handleGameConfigCreate(w http.ResponseWriter, r *http.Request, gameIDStr string) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}
	
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}
	
	ctx := r.Context()
	
	// Parse form data
	name := strings.TrimSpace(r.FormValue("name"))
	image := strings.TrimSpace(r.FormValue("image"))
	argsTemplate := r.FormValue("args_template")
	if name == "" || image == "" {
		writeHTMXError(w, r, http.StatusBadRequest, "Name and image are required.")
		return
	}

	req := &manmanpb.CreateGameConfigRequest{
		GameId:        gameID,
		Name:          name,
		Image:         image,
		ArgsTemplate: argsTemplate,
		EnvTemplate:  make(map[string]string),
	}
	
	config, err := app.grpc.CreateGameConfig(ctx, req)
	if err != nil {
		log.Printf("Error creating config: %v", err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, "create this config"))
		return
	}
	
	// Redirect to config detail page
	w.Header().Set("HX-Redirect", "/games/"+gameIDStr+"/configs/"+strconv.FormatInt(config.ConfigId, 10))
	w.WriteHeader(http.StatusOK)
}

func (app *App) handleGameConfigEdit(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	
	configID, err := strconv.ParseInt(configIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid config ID", http.StatusBadRequest)
		return
	}
	
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}
	
	ctx := r.Context()
	
	// Parse form data
	name := r.FormValue("name")
	image := r.FormValue("image")
	argsTemplate := r.FormValue("args_template")
	
	req := &manmanpb.UpdateGameConfigRequest{
		ConfigId:      configID,
		Name:          name,
		Image:         image,
		ArgsTemplate:  argsTemplate,
	}
	
	_, err = app.grpc.UpdateGameConfig(ctx, req)
	if err != nil {
		log.Printf("Error updating config: %v", err)
		http.Error(w, "Failed to update config", http.StatusInternalServerError)
		return
	}
	
	// Redirect back to config detail
	w.Header().Set("HX-Redirect", "/games/"+gameIDStr+"/configs/"+configIDStr)
	w.WriteHeader(http.StatusOK)
}

func (app *App) handleGameConfigDelete(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	
	configID, err := strconv.ParseInt(configIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid config ID", http.StatusBadRequest)
		return
	}
	
	ctx := r.Context()
	
	err = app.grpc.DeleteGameConfig(ctx, configID)
	if err != nil {
		log.Printf("Error deleting config: %v", err)
		http.Error(w, "Failed to delete config", http.StatusInternalServerError)
		return
	}
	
	// Redirect to game detail
	w.Header().Set("HX-Redirect", "/games/"+gameIDStr)
	w.WriteHeader(http.StatusOK)
}

func (app *App) handleGameConfigUpdateEnv(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	configID, err := strconv.ParseInt(configIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid config ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	envJSON := strings.TrimSpace(r.FormValue("env_template_json"))
	envTemplate := map[string]string{}
	if envJSON != "" {
		if err := json.Unmarshal([]byte(envJSON), &envTemplate); err != nil {
			http.Error(w, "Invalid env template JSON", http.StatusBadRequest)
			return
		}
	}

	ctx := r.Context()
	req := &manmanpb.UpdateGameConfigRequest{
		ConfigId:    configID,
		EnvTemplate: envTemplate,
		UpdatePaths: []string{"env_template"},
	}

	_, err = app.grpc.UpdateGameConfig(ctx, req)
	if err != nil {
		log.Printf("Error updating env template: %v", err)
		http.Error(w, "Failed to update env template", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Redirect", "/games/"+gameIDStr+"/configs/"+configIDStr)
	w.WriteHeader(http.StatusOK)
}


// Addon Path Preset handlers

func (app *App) handleCreateAddonPathPreset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()

	gameIDStr := r.FormValue("game_id")
	name := r.FormValue("name")
	description := r.FormValue("description")
	installationPath := r.FormValue("installation_path")

	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game_id", http.StatusBadRequest)
		return
	}

	_, err = app.grpc.CreateAddonPathPreset(ctx, gameID, name, description, installationPath)
	if err != nil {
		log.Printf("Error creating preset: %v", err)
		http.Error(w, "Failed to create preset", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/games/"+gameIDStr, http.StatusSeeOther)
}

func (app *App) handleDeleteAddonPathPreset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()

	presetIDStr := r.FormValue("preset_id")
	gameIDStr := r.FormValue("game_id")

	presetID, err := strconv.ParseInt(presetIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid preset_id", http.StatusBadRequest)
		return
	}

	err = app.grpc.DeleteAddonPathPreset(ctx, presetID)
	if err != nil {
		log.Printf("Error deleting preset: %v", err)
		http.Error(w, "Failed to delete preset", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/games/"+gameIDStr, http.StatusSeeOther)
}

// computeOverviewStatus maps a deployment's latest session and pending restart state
// to one of the four gamer-facing high-visibility overview statuses:
// Online, Offline, Restarting, or Error.
func computeOverviewStatus(latest *manmanpb.Session, restartState *manmanpb.PendingRestartState) (status string, variant string, isTransient bool) {
	if restartState != nil && restartState.GetStatus() == "pending" {
		return "Restarting", "info", true
	}
	if latest != nil && (latest.GetStatus() == "starting" || latest.GetStatus() == "stopping") {
		return "Restarting", "info", true
	}
	if restartState != nil && (restartState.GetStatus() == "failed" || restartState.GetStatus() == "expired") {
		return "Error", "error", false
	}
	if latest != nil && (latest.GetStatus() == "crashed" || latest.GetStatus() == "error" || latest.GetStatus() == "failed" || latest.GetStatus() == "lost") {
		return "Error", "error", false
	}
	if latest != nil && latest.GetStatus() == "running" {
		return "Online", "success", false
	}
	return "Offline", "neutral", false
}

// buildGameOverviewData assembles the Daily Ops overview data for a game.
func (app *App) buildGameOverviewData(ctx context.Context, gameID int64, configs []*manmanpb.GameConfig, allDeployments []*manmanpb.ServerGameConfig) (pages.GameOverviewData, error) {
	if configs == nil {
		var err error
		configs, err = app.grpc.ListGameConfigs(ctx, gameID)
		if err != nil {
			return pages.GameOverviewData{GameID: gameID}, fmt.Errorf("failed to list game configs: %w", err)
		}
	}
	if allDeployments == nil {
		var err error
		allDeployments, err = app.grpc.ListServerGameConfigs(ctx, 0)
		if err != nil {
			return pages.GameOverviewData{GameID: gameID}, fmt.Errorf("failed to list server game configs: %w", err)
		}
	}

	configByID := make(map[int64]*manmanpb.GameConfig, len(configs))
	for _, c := range configs {
		configByID[c.GetConfigId()] = c
	}

	var gameDeployments []*manmanpb.ServerGameConfig
	var sgcIDs []int64
	for _, d := range allDeployments {
		if _, ok := configByID[d.GetGameConfigId()]; ok {
			gameDeployments = append(gameDeployments, d)
			sgcIDs = append(sgcIDs, d.GetServerGameConfigId())
		}
	}

	sort.Slice(gameDeployments, func(i, j int) bool {
		return gameDeployments[i].GetServerGameConfigId() < gameDeployments[j].GetServerGameConfigId()
	})

	if len(gameDeployments) == 0 {
		return pages.GameOverviewData{
			GameID: gameID,
		}, nil
	}

	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("Warning: failed to fetch servers for overview: %v", err)
		servers = nil
	}
	serverByID := make(map[int64]*manmanpb.Server, len(servers))
	for _, s := range servers {
		serverByID[s.GetServerId()] = s
	}

	sessions, err := app.grpc.ListSessions(ctx, false)
	if err != nil {
		log.Printf("Warning: failed to fetch sessions for overview: %v", err)
		sessions = nil
	}
	sessionsBySGC := make(map[int64][]*manmanpb.Session, len(sessions))
	for _, s := range sessions {
		sessionsBySGC[s.GetServerGameConfigId()] = append(sessionsBySGC[s.GetServerGameConfigId()], s)
	}

	restartStates, err := app.grpc.ListPendingRestarts(ctx, sgcIDs)
	if err != nil {
		log.Printf("Warning: failed to list pending restarts for overview: %v", err)
		restartStates = nil
	}

	depOverviews := make([]pages.GameDeploymentOverview, 0, len(gameDeployments))
	for _, d := range gameDeployments {
		cfg := configByID[d.GetGameConfigId()]
		server := serverByID[d.GetServerId()]
		latest := components.LatestSession(sessionsBySGC[d.GetServerGameConfigId()])
		restartState := restartStates[d.GetServerGameConfigId()]

		depOverviews = append(depOverviews, buildGameDeploymentOverview(gameID, cfg, server, d, latest, restartState))
	}

	return pages.GameOverviewData{
		GameID:      gameID,
		Deployments: depOverviews,
	}, nil
}

// buildGameDeploymentOverview builds one deployment's Daily Ops Overview
// entry (pages.GameDeploymentOverview): status/variant/isTransient
// (computeOverviewStatus), uptime, connect address, Start/Stop/Restart
// availability, display name, and link-outs. Shared by buildGameOverviewData
// (the detail page's Overview tab) and buildGameRows (the Games list row's
// expanded panel) so the two surfaces derive a deployment's ops state
// identically -- issues no RPCs itself, callers already hold everything it
// needs.
func buildGameDeploymentOverview(gameID int64, cfg *manmanpb.GameConfig, server *manmanpb.Server, d *manmanpb.ServerGameConfig, latest *manmanpb.Session, restartState *manmanpb.PendingRestartState) pages.GameDeploymentOverview {
	status, variant, isTransient := computeOverviewStatus(latest, restartState)

	uptime := "—"
	if status == "Online" && latest != nil && latest.GetStartedAt() > 0 {
		uptime = computeUptime(latest.GetStartedAt())
	} else if status == "Restarting" {
		uptime = "Restarting..."
	}

	var hostPublicAddress string
	var serverName string
	if server != nil {
		hostPublicAddress = server.GetHostPublicAddress()
		serverName = server.GetName()
	}
	if serverName == "" {
		serverName = fmt.Sprintf("Server %d", d.GetServerId())
	}

	var configName string
	if cfg != nil {
		configName = cfg.GetName()
	}
	if configName == "" {
		configName = fmt.Sprintf("Config %d", d.GetGameConfigId())
	}
	displayName := fmt.Sprintf("%s on %s", configName, serverName)

	var logsURL string
	if latest != nil {
		logsURL = fmt.Sprintf("/sessions/%d", latest.GetSessionId())
	}

	connect := components.BuildConnectAddressView(hostPublicAddress, d.GetPortBindings())

	canStart := (status == "Offline" || status == "Error")
	canStop := (status == "Online")
	canRestart := (status == "Online" || status == "Error")

	return pages.GameDeploymentOverview{
		SGCID:         d.GetServerGameConfigId(),
		ServerID:      d.GetServerId(),
		ServerName:    serverName,
		ConfigID:      d.GetGameConfigId(),
		ConfigName:    configName,
		DisplayName:   displayName,
		Status:        status,
		StatusVariant: variant,
		Uptime:        uptime,
		Connect:       connect,
		CanStart:      canStart,
		CanStop:       canStop,
		CanRestart:    canRestart,
		IsTransient:   isTransient,
		LogsURL:       logsURL,
		// The config-level Actions management page (C23/M3): the existing
		// Actions surface (console commands) -- also backs this
		// deployment's Customize control (deployment settings blade), same
		// URL shape buildGameDeploymentRow computes for the Advanced tab.
		ActionsURL: fmt.Sprintf("/games/%d/configs/%d/actions", gameID, cfg.GetConfigId()),
	}
}

// handleGameOverview serves GET /games/{id}/overview and POST /games/{id}/overview/action.
func (app *App) handleGameOverview(w http.ResponseWriter, r *http.Request, gameIDStr string) {
	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form data", http.StatusBadRequest)
			return
		}

		sgcIDStr := strings.TrimSpace(r.FormValue("sgc_id"))
		action := strings.TrimSpace(r.FormValue("action"))

		sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
		if err != nil {
			http.Error(w, "Invalid sgc_id", http.StatusBadRequest)
			return
		}

		var actionErr string
		switch action {
		case "start":
			if _, err := boundDeploymentRPC(ctx, app.deploymentActionBound(), func(c context.Context) (*manmanpb.Session, error) {
				return app.grpc.StartSession(c, sgcID, false)
			}); err != nil {
				log.Printf("Error starting deployment %d: %v", sgcID, err)
				actionErr = deploymentStartErrorMessage(err)
			}
		case "stop":
			actionErr = app.stopDeployment(ctx, sgcID)
		case "restart":
			actionErr = app.restartDeployment(ctx, sgcID)
		default:
			http.Error(w, "Unknown action", http.StatusBadRequest)
			return
		}

		if r.Header.Get("HX-Request") == "" {
			http.Redirect(w, r, "/games/"+gameIDStr, http.StatusSeeOther)
			return
		}

		overviewData, err := app.buildGameOverviewData(ctx, gameID, nil, nil)
		if err != nil {
			log.Printf("Error building overview data: %v", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		overviewData.ActionError = actionErr

		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		if err := pages.GameOverview(overviewData).Render(ctx, w); err != nil {
			log.Printf("Error rendering overview template: %v", err)
		}
		return
	}

	if r.Method == http.MethodGet {
		overviewData, err := app.buildGameOverviewData(ctx, gameID, nil, nil)
		if err != nil {
			log.Printf("Error building overview data: %v", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		if err := pages.GameOverview(overviewData).Render(ctx, w); err != nil {
			log.Printf("Error rendering overview template: %v", err)
		}
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

