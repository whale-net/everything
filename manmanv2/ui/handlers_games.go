package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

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
	layoutData := pageMeta(title, user)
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
			// Retired legacy Daily Ops panel.
			redirectRetiredGameOrConfig(w, r, gameIDStr, "")
			return
		case "workshop-panel":
			// GET /games/{id}/workshop-panel: the Workshop Libraries panel
			// fragment, see handlers_games_libraries.go.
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
		case "update-env", "editor":
			// Retired legacy env save and Config Editor blade.
			redirectRetiredGameOrConfig(w, r, gameIDStr, configIDStr)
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

	layoutData := pageMeta("Create Configuration", user)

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

