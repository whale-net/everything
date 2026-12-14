package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// renderGamePage renders the Game page for /games/{id}.
func (app *App) renderGamePage(w http.ResponseWriter, r *http.Request, gameID int64) {
	ctx := r.Context()
	user := htmxauth.GetUser(ctx)

	game, err := app.grpc.GetGame(ctx, gameID)
	if err != nil {
		log.Printf("Error fetching game %d: %v", gameID, err)
		http.Error(w, "Game not found", http.StatusNotFound)
		return
	}

	layoutData, err := app.buildTemplLayoutData(r, game.GetName(), "Games", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}

	data := app.loadGamePageData(ctx, game, layoutData.Servers)
	data.Workspace = components.WorkspaceData{Layout: layoutData, Active: components.SectionGames}
	data.IsAdmin = components.HasAdminRole(user)
	RenderTempl(w, r, game.GetName(), pages.GamePage(data))
}

// loadGamePageData loads everything the Game page shows beyond the game.
// Each part degrades to empty with a warning.
func (app *App) loadGamePageData(ctx context.Context, game *manmanpb.Game, servers []*manmanpb.Server) pages.GamePageData {
	gameID := game.GetGameId()
	configs := app.gameConfigs(ctx, gameID)

	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: game %d: list deployments: %v", gameID, err)
	}
	sessions, err := app.grpc.ListSessions(ctx, false)
	if err != nil {
		log.Printf("WARNING: game %d: list sessions: %v", gameID, err)
	}
	tree := assembleGamesTree([]*manmanpb.Game{game}, configs, deployments, servers, sessions, nil)[0]
	deps := tree.Deployments()

	data := pages.GamePageData{
		Game:            game,
		Rollup:          tree.Rollup(),
		Running:         pages.RunningCount(deps),
		DeploymentCount: len(deps),
		Actions:         app.gameActionRows(ctx, gameID, configs),
		LibraryCount:    app.gameLibraryCount(ctx, gameID),
		BackupSchedules: app.gameBackupScheduleCount(ctx, gameID),
	}
	for _, c := range tree.Configs {
		data.Configs = append(data.Configs, pages.GameConfigRow{
			ConfigID: c.ID(),
			Name:     c.Config.GetName(),
			Status:   pages.StatusCounts(c.Deployments),
			Mods:     app.configModNames(ctx, c.ID()),
		})
	}

	st, err := app.loadGameEnvState(ctx, gameID, configs)
	if err != nil {
		log.Printf("WARNING: game %d: read default environment: %v", gameID, err)
		st = &gameEnvState{gameID: gameID, configs: configs}
	}
	data.Env = st.form(st.saved)
	return data
}

// gameConfigs lists the game's configs, keeping only rows owned by the game.
func (app *App) gameConfigs(ctx context.Context, gameID int64) []*manmanpb.GameConfig {
	all, err := app.grpc.ListGameConfigs(ctx, gameID)
	if err != nil {
		log.Printf("WARNING: game %d: list configs: %v", gameID, err)
		return nil
	}
	out := make([]*manmanpb.GameConfig, 0, len(all))
	for _, c := range all {
		if c.GetGameId() == gameID {
			out = append(out, c)
		}
	}
	return out
}

// configModNames lists the Workshop libraries attached to a config.
func (app *App) configModNames(ctx context.Context, configID int64) []string {
	libs, err := app.grpc.ListGameConfigLibraries(ctx, configID)
	if err != nil {
		log.Printf("WARNING: config %d: list libraries: %v", configID, err)
		return nil
	}
	names := make([]string, 0, len(libs))
	for _, l := range libs {
		names = append(names, l.GetName())
	}
	return names
}

func (app *App) gameLibraryCount(ctx context.Context, gameID int64) int {
	libs, err := app.grpc.ListLibraries(ctx, quickLookLibraryLimit, 0, gameID)
	if err != nil {
		log.Printf("WARNING: game %d: list libraries: %v", gameID, err)
		return 0
	}
	return len(libs)
}

func (app *App) gameBackupScheduleCount(ctx context.Context, gameID int64) int {
	items, err := app.grpc.ListBackupConfigItems(ctx)
	if err != nil {
		log.Printf("WARNING: game %d: list backup schedules: %v", gameID, err)
		return 0
	}
	n := 0
	for _, it := range items {
		if it.GetGameId() == gameID {
			n++
		}
	}
	return n
}

// commandPlaceholder matches a Go template field such as {{.message}}.
var commandPlaceholder = regexp.MustCompile(`\{\{\s*\.(\w+)\s*\}\}`)

// displayCommand shows a command template's inputs as {message}.
func displayCommand(tmpl string) string {
	return commandPlaceholder.ReplaceAllString(tmpl, "{$1}")
}

// gameActionRows lists the game-level commands with the configs that
// override or hide each one.
func (app *App) gameActionRows(ctx context.Context, gameID int64, configs []*manmanpb.GameConfig) []pages.GameActionRow {
	scope, err := app.grpc.GetActionScope(ctx, "game", gameID)
	if err != nil {
		log.Printf("WARNING: game %d: load actions: %v", gameID, err)
		return nil
	}
	own := append([]*manmanpb.ActionDefinition(nil), scope.GetOwnActions()...)
	sort.SliceStable(own, func(i, j int) bool { return own[i].GetDisplayOrder() < own[j].GetDisplayOrder() })

	overridden := map[int64][]string{}
	hidden := map[int64][]string{}
	for _, c := range configs {
		cs, err := app.grpc.GetActionScope(ctx, "game_config", c.GetConfigId())
		if err != nil {
			log.Printf("WARNING: config %d: load actions: %v", c.GetConfigId(), err)
			continue
		}
		for _, o := range cs.GetInherited() {
			if o.GetHidden() {
				hidden[o.GetGameActionId()] = append(hidden[o.GetGameActionId()], c.GetName())
			} else if o.GetOverrideAction() != nil {
				overridden[o.GetGameActionId()] = append(overridden[o.GetGameActionId()], c.GetName())
			}
		}
	}

	rows := make([]pages.GameActionRow, 0, len(own))
	for _, a := range own {
		label := a.GetLabel()
		if label == "" {
			label = a.GetName()
		}
		rows = append(rows, pages.GameActionRow{
			Label:        label,
			Command:      displayCommand(a.GetCommandTemplate()),
			Confirms:     a.GetRequiresConfirmation(),
			Disabled:     !a.GetEnabled(),
			OverriddenBy: overridden[a.GetActionId()],
			HiddenBy:     hidden[a.GetActionId()],
		})
	}
	return rows
}

// --- Default environment editor ---

// gameEnvVar is one KEY=VALUE default, in template order.
type gameEnvVar struct {
	key, value string
}

// gameEnvState is the saved default environment and what the draft is
// compared against.
type gameEnvState struct {
	gameID   int64
	strategy *manmanpb.ConfigurationStrategy
	saved    []gameEnvVar
	configs  []*manmanpb.GameConfig
}

func (app *App) loadGameEnvState(ctx context.Context, gameID int64, configs []*manmanpb.GameConfig) (*gameEnvState, error) {
	st := &gameEnvState{gameID: gameID, configs: configs}
	resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID})
	if err != nil {
		return nil, fmt.Errorf("list configuration strategies: %w", err)
	}
	if s := findEnvStrategy(resp.GetStrategies()); s != nil {
		st.strategy = s
		st.saved = parseGameEnv(s.GetBaseTemplate())
	}
	return st, nil
}

// parseGameEnv reads KEY=VALUE lines in order; a repeated key keeps its
// first position and last value, as the properties renderer does.
func parseGameEnv(content string) []gameEnvVar {
	var out []gameEnvVar
	index := map[string]int{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		if i, seen := index[key]; seen {
			out[i].value = strings.TrimSpace(value)
			continue
		}
		index[key] = len(out)
		out = append(out, gameEnvVar{key: key, value: strings.TrimSpace(value)})
	}
	return out
}

func serializeGameEnv(vars []gameEnvVar) string {
	var b strings.Builder
	for _, v := range vars {
		b.WriteString(v.key + "=" + v.value + "\n")
	}
	return b.String()
}

// envFingerprint identifies a saved base template, so a save made against
// defaults someone else has since changed is refused.
func envFingerprint(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:8])
}

func (st *gameEnvState) baseTemplate() string { return st.strategy.GetBaseTemplate() }

// frame is the editor's clean frame.
func (st *gameEnvState) frame() components.EditorFrameData {
	target := pages.GameDefaultEnvURL(st.gameID)
	return components.EditorFrameData{
		Scope:      fmt.Sprintf("game:%d:env", st.gameID),
		SaveURL:    target,
		DiscardURL: target,
	}
}

// form renders vars as the editor's rows.
func (st *gameEnvState) form(vars []gameEnvVar) pages.GameEnvForm {
	f := pages.GameEnvForm{GameID: st.gameID, Frame: st.frame(), Base: envFingerprint(st.baseTemplate())}
	for _, v := range vars {
		row := pages.GameEnvRow{Key: v.key, Value: v.value}
		for _, c := range st.configs {
			if _, ok := c.GetEnvTemplate()[v.key]; ok {
				row.SetBy = append(row.SetBy, pages.GameConfigLink{Name: c.GetName(), URL: components.ConfigPageURL(st.gameID, c.GetConfigId())})
			}
		}
		f.Rows = append(f.Rows, row)
	}
	return f
}

// changes counts variables added, removed or changed against the saved set.
func (st *gameEnvState) changes(draft []gameEnvVar) int {
	saved := make(map[string]string, len(st.saved))
	for _, v := range st.saved {
		saved[v.key] = v.value
	}
	n := 0
	seen := map[string]bool{}
	for _, v := range draft {
		seen[v.key] = true
		if old, ok := saved[v.key]; !ok || old != v.value {
			n++
		}
	}
	for k := range saved {
		if !seen[k] {
			n++
		}
	}
	return n
}

// gameEnvDraft is the posted default environment.
type gameEnvDraft struct {
	vars             []gameEnvVar
	newKey, newValue string
	base             string
}

func parseGameEnvDraft(form url.Values) gameEnvDraft {
	d := gameEnvDraft{
		newKey:   strings.TrimSpace(form.Get("new_key")),
		newValue: strings.TrimSpace(form.Get("new_value")),
		base:     form.Get("env_base"),
	}
	for _, i := range postedIndices(form, "env") {
		key := strings.TrimSpace(form.Get(fmt.Sprintf("env.%d.key", i)))
		if key == "" {
			continue
		}
		d.vars = append(d.vars, gameEnvVar{key: key, value: strings.TrimSpace(form.Get(fmt.Sprintf("env.%d.value", i)))})
	}
	return d
}

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// addNewVar moves the typed variable into the draft, or explains why not.
func (d *gameEnvDraft) addNewVar() string {
	switch {
	case d.newKey == "":
		return "Name the variable."
	case !envKeyPattern.MatchString(d.newKey):
		return "Use letters, digits and underscores, not starting with a digit."
	}
	for _, v := range d.vars {
		if v.key == d.newKey {
			return d.newKey + " is already a default. Edit its value in the table."
		}
	}
	d.vars = append(d.vars, gameEnvVar{key: d.newKey, value: d.newValue})
	d.newKey, d.newValue = "", ""
	return ""
}

// view renders the draft with its frame state and inline errors.
func (st *gameEnvState) view(d gameEnvDraft, keyErr string) pages.GameEnvForm {
	f := st.form(d.vars)
	f.NewKey, f.NewValue, f.NewKeyError = d.newKey, d.newValue, keyErr
	f.Frame.Changes = st.changes(d.vars)
	switch {
	case keyErr != "":
		f.Frame.State = components.EditorInvalid
		f.Frame.Errors = []components.FieldError{{Field: "new_key", Message: keyErr}}
	case f.Frame.Changes > 0:
		f.Frame.State = components.EditorDirty
	}
	return f
}

// UpdateEnvStrategyBase replaces an env strategy's game-level base template.
func (c *ControlClient) UpdateEnvStrategyBase(ctx context.Context, strategyID int64, base string) error {
	_, err := c.api.UpdateConfigurationStrategy(ctx, &manmanpb.UpdateConfigurationStrategyRequest{
		StrategyId:   strategyID,
		BaseTemplate: base,
		UpdatePaths:  []string{"base_template"},
	})
	return err
}

const staleGameEnvMessage = "Someone else changed these defaults since you loaded them. Your draft is kept; Discard to load the current values."

// handleGameDefaultEnv serves /games/{id}/default-env: GET renders the saved
// editor (Discard), POST applies an op or saves the whole draft.
func (app *App) handleGameDefaultEnv(w http.ResponseWriter, r *http.Request, gameID int64) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	ctx := r.Context()
	st, err := app.loadGameEnvState(ctx, gameID, app.gameConfigs(ctx, gameID))
	if err != nil {
		log.Printf("ERROR: game %d default environment: load: %v", gameID, err)
		writeEditorLoadError(w, r, "Could not load this game's default environment. Your draft is still on screen; try again.")
		return
	}
	if r.Method == http.MethodGet {
		writeGameEnvForm(w, r, st.form(st.saved))
		return
	}
	if err := r.ParseForm(); err != nil {
		writeEditorToastError(w, r, http.StatusBadRequest, "The draft could not be read. Your edits are still on screen.")
		return
	}

	d := parseGameEnvDraft(r.PostForm)
	if op := r.PostForm.Get(components.EditorOpField); op == pages.GameEnvOpAdd {
		keyErr := d.addNewVar()
		writeGameEnvForm(w, r, st.view(d, keyErr))
		return
	}

	// A typed but not yet added variable saves with the draft.
	if d.newKey != "" {
		if keyErr := d.addNewVar(); keyErr != "" {
			renderFormWithErrors(w, r, pages.GameDefaultEnvForm(st.view(d, keyErr)), "Fix the highlighted variable, then save.")
			return
		}
	}
	if d.base != envFingerprint(st.baseTemplate()) {
		f := st.view(d, "")
		f.Frame = editorFailedFrame(f.Frame, staleGameEnvMessage)
		f.Frame.Changes = st.changes(d.vars)
		renderFormWithErrors(w, r, pages.GameDefaultEnvForm(f), staleGameEnvMessage)
		return
	}
	if st.changes(d.vars) == 0 {
		writeGameEnvForm(w, r, st.form(st.saved))
		return
	}
	if err := app.saveGameEnv(ctx, st, d.vars); err != nil {
		log.Printf("WARNING: game %d default environment: save: %v", gameID, err)
		msg := actionErrorMessage(err, "save the default environment")
		f := st.view(d, "")
		f.Frame = editorFailedFrame(f.Frame, msg)
		f.Frame.Changes = st.changes(d.vars)
		renderFormWithErrors(w, r, pages.GameDefaultEnvForm(f), msg)
		return
	}
	log.Printf("INFO: saved default environment for game %d (%d variables)", gameID, len(d.vars))
	saved, err := app.loadGameEnvState(ctx, gameID, st.configs)
	if err != nil {
		log.Printf("WARNING: game %d default environment: reload after save: %v", gameID, err)
		saved = st
		saved.saved = d.vars
	}
	setToast(w, toastSuccess, "Saved the default environment. Configs pick it up on their next start.")
	writeGameEnvForm(w, r, saved.form(saved.saved))
}

// saveGameEnv writes vars as the env strategy's base template, creating the
// strategy on a game that has none.
func (app *App) saveGameEnv(ctx context.Context, st *gameEnvState, vars []gameEnvVar) error {
	strategy := st.strategy
	if strategy == nil {
		created, err := app.grpc.GetAPI().CreateConfigurationStrategy(ctx, &manmanpb.CreateConfigurationStrategyRequest{
			GameId:       st.gameID,
			Name:         "Environment Variables",
			Description:  "Game default environment",
			StrategyType: manman.StrategyTypeEnvVars,
			BaseTemplate: serializeGameEnv(vars),
		})
		if err != nil {
			return fmt.Errorf("create env_vars strategy: %w", err)
		}
		st.strategy = created.GetStrategy()
		return nil
	}
	return app.grpc.UpdateEnvStrategyBase(ctx, strategy.GetStrategyId(), serializeGameEnv(vars))
}

// writeGameEnvForm writes the default environment editor alone, 200.
func writeGameEnvForm(w http.ResponseWriter, r *http.Request, f pages.GameEnvForm) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.GameDefaultEnvForm(f).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: render game default environment: %v", err)
	}
}
