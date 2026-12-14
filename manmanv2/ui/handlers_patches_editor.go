package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/whale-net/everything/libs/go/htmxauth"

	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// patchEditorScope identifies one patch editor: one file (strategy) at one
// level, config or deployment.
type patchEditorScope struct {
	Level      pages.PatchesEditorLevel
	GameID     int64
	ConfigID   int64
	SGCID      int64
	StrategyID int64
}

// apiLevel is the patch level string the control API expects.
func (s patchEditorScope) apiLevel() string {
	if s.Level == pages.PatchesEditorLevelDeployment {
		return manman.PatchLevelServerGameConfig
	}
	return manman.PatchLevelGameConfig
}

// entityID is the config or deployment id the scope's patches belong to.
func (s patchEditorScope) entityID() int64 {
	if s.Level == pages.PatchesEditorLevelDeployment {
		return s.SGCID
	}
	return s.ConfigID
}

// handleConfigPatchesEditor serves GET/POST
// /games/{gameID}/configs/{configID}/patches/{strategyID}.
func (app *App) handleConfigPatchesEditor(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr, strategyIDStr string) {
	gameID, err1 := strconv.ParseInt(gameIDStr, 10, 64)
	configID, err2 := strconv.ParseInt(configIDStr, 10, 64)
	if err1 != nil || err2 != nil {
		http.Error(w, "Invalid config ID", http.StatusBadRequest)
		return
	}
	strategyID, ok := parseOptionalStrategyID(w, strategyIDStr)
	if !ok {
		return
	}
	app.servePatchesEditor(w, r, patchEditorScope{
		Level:      pages.PatchesEditorLevelConfig,
		GameID:     gameID,
		ConfigID:   configID,
		StrategyID: strategyID,
	})
}

// handleDeploymentPatchesEditor serves GET/POST
// /deployments/{sgcID}/patches/{strategyID}.
func (app *App) handleDeploymentPatchesEditor(w http.ResponseWriter, r *http.Request, sgcIDStr, strategyIDStr string) {
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		http.Error(w, "Invalid deployment ID", http.StatusBadRequest)
		return
	}
	strategyID, ok := parseOptionalStrategyID(w, strategyIDStr)
	if !ok {
		return
	}
	app.servePatchesEditor(w, r, patchEditorScope{
		Level:      pages.PatchesEditorLevelDeployment,
		SGCID:      sgcID,
		StrategyID: strategyID,
	})
}

// parseOptionalStrategyID reads the strategy path segment; empty means the
// editor picks the first file.
func parseOptionalStrategyID(w http.ResponseWriter, s string) (int64, bool) {
	if s == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid file ID", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

// servePatchesEditor dispatches load (GET) and save (POST) for one scope.
func (app *App) servePatchesEditor(w http.ResponseWriter, r *http.Request, scope patchEditorScope) {
	switch r.Method {
	case http.MethodGet:
		app.getPatchesEditor(w, r, scope)
	case http.MethodPost:
		app.postPatchesEditor(w, r, scope)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// patchesEditorState is a loaded editor: the page data plus what the draft
// is compared against.
type patchesEditorState struct {
	data  pages.PatchesEditorData
	saved *manmanpb.ConfigurationPatchScope
	// savedRows are the saved scope's rows in apply order.
	savedRows []pages.PatchEditorRow
	// configRows are the config's saved patches of this file, applied
	// before a deployment's own (deployment level only).
	configRows []pages.PatchEditorRow
	// liveStart is the running session's start (unix), 0 when not running.
	liveStart int64
	// updatedAt maps the edited level's saved patch ids to their last save;
	// configUpdated is the newest config-level save of this file.
	updatedAt     map[int64]int64
	configUpdated int64
}

// getPatchesEditor renders the saved scope: the whole page, or only the
// form for an htmx request (Discard).
func (app *App) getPatchesEditor(w http.ResponseWriter, r *http.Request, scope patchEditorScope) {
	ctx := r.Context()
	full := r.Header.Get("HX-Request") == ""
	st, err := app.loadPatchesEditor(ctx, &scope, full)
	if err != nil {
		writePatchesEditorLoadError(w, r, scope, err)
		return
	}
	rows := append([]pages.PatchEditorRow(nil), st.savedRows...)
	st.finish(rows, scopeVolumeID(rows))
	st.data.Frame.State = components.EditorClean
	app.renderPatchesEditor(w, r, st.data)
}

// postPatchesEditor applies a draft op or saves the draft as one scope.
// Every outcome but a successful save re-renders the posted draft unchanged.
func (app *App) postPatchesEditor(w http.ResponseWriter, r *http.Request, scope patchEditorScope) {
	ctx := r.Context()
	parseErr := r.ParseForm()
	rows, rowsErr := parsePatchDraft(r.PostForm)
	if rowsErr != nil {
		// No rows could be rebuilt; an unswapped error keeps the draft on screen.
		log.Printf("WARNING: patch editor: malformed draft (strategy %d): %v", scope.StrategyID, rowsErr)
		writeEditorToastError(w, r, http.StatusBadRequest, "The draft could not be read ("+rowsErr.Error()+"). Your edits are still on screen; reload to start over.")
		return
	}
	volumeID := postedScopeVolume(r.PostForm, rows)
	st, loadErr := app.loadPatchesEditor(ctx, &scope, false)
	if loadErr != nil {
		// The save does not need the editor chrome; render what loaded.
		log.Printf("WARNING: patch editor: load before save (strategy %d, %s %d): %v", scope.StrategyID, scope.apiLevel(), scope.entityID(), loadErr)
		if st == nil {
			st = &patchesEditorState{}
		}
		st.data.Frame = patchesEditorFrame(scope)
		st.data.StrategyID = scope.StrategyID
		st.data.Level = scope.Level
	}
	st.data.Selected = r.PostForm.Get(components.EditorSelectedField)
	draftVersion, saveVersion, verErr := postedEditorVersions(r.PostForm)
	st.data.Frame.Version = draftVersion
	render := func(state components.EditorState) {
		st.finish(rows, volumeID)
		if state == components.EditorDirty && st.data.Frame.Changes == 0 && st.data.Frame.Conflict == nil && st.data.Frame.SaveError == "" {
			state = components.EditorClean
		}
		st.data.Frame.State = state
		app.renderPatchesEditor(w, r, st.data)
	}

	if parseErr != nil || verErr != nil {
		log.Printf("WARNING: patch editor: unreadable draft (strategy %d): form=%v version=%v", scope.StrategyID, parseErr, verErr)
		st.data.Frame = editorFailedFrame(st.data.Frame, lostVersionMessage)
		render(components.EditorSaveFailed)
		return
	}
	if errors.Is(loadErr, errPatchesEditorNotFound) {
		st.data.Frame = editorFailedFrame(st.data.Frame, "this file or its owner no longer exists. Copy your edits before leaving.")
		render(components.EditorSaveFailed)
		return
	}
	if scope.StrategyID == 0 {
		st.data.Frame = editorFailedFrame(st.data.Frame, saveUnreachableMessage)
		render(components.EditorSaveFailed)
		return
	}

	if op := r.PostForm.Get(components.EditorOpField); op != "" {
		rows, st.data.Selected = applyPatchesEditorOp(rows, op, st.data.Selected, st.data.FileKind)
		render(components.EditorDirty)
		return
	}

	if errs := patchParseErrors(rows, st.data.FileFormat); len(errs) > 0 {
		st.data.Frame.Errors = errs
		render(components.EditorInvalid)
		return
	}

	resp, saveErr := app.grpc.SaveConfigurationPatchScope(ctx, &manmanpb.SaveConfigurationPatchScopeRequest{
		StrategyId:      scope.StrategyID,
		Level:           scope.apiLevel(),
		EntityId:        scope.entityID(),
		ExpectedVersion: saveVersion,
		Patches:         patchRowsToProto(rows, volumeID),
	})
	res := mapEditorSaveResult(st.data.Frame, r.PostForm, saveErr, renderPatchScopeText)
	st.data.Frame = res.Frame
	if saveErr != nil {
		st.data.Frame.Errors = remapPatchFieldErrors(st.data.Frame.Errors, rows)
		log.Printf("WARNING: save patch scope (strategy %d, %s %d): %v", scope.StrategyID, scope.apiLevel(), scope.entityID(), saveErr)
		render(st.data.Frame.State)
		return
	}
	saved := resp.GetScope()
	st.saved = saved
	st.savedRows = patchRowsFromProto(saved.GetPatches(), st.data.FileKind)
	st.data.Selected = savedPatchSelection(rows, st.data.Selected, st.savedRows)
	app.refreshPatchTimes(ctx, scope, st)
	st.data.Frame.Version = saved.GetVersion()
	st.data.Frame.Warnings = resp.GetWarnings()
	rows = append([]pages.PatchEditorRow(nil), st.savedRows...)
	volumeID = scopeVolumeID(rows)
	st.finish(rows, volumeID)
	st.data.Frame.State = components.EditorClean
	st.data.Frame.Changes = 0
	app.renderPatchesEditor(w, r, st.data)
}

// savedPatchSelection keeps the selected patch selected after a save; a
// selected new patch maps to the saved patch at its position.
func savedPatchSelection(draft []pages.PatchEditorRow, selected string, saved []pages.PatchEditorRow) string {
	kept := 0
	for i, p := range draft {
		if p.Removed {
			continue
		}
		if pages.PatchItemKey(i, p) == selected && kept < len(saved) {
			return pages.PatchKeyForID(saved[kept].PatchID)
		}
		kept++
	}
	return selected
}

// finish fills the page data from a draft: rows, the scope volume, which
// patches changed or need a restart, the change count and the preview.
func (st *patchesEditorState) finish(rows []pages.PatchEditorRow, volumeID int64) {
	savedByID := map[int64]pages.PatchEditorRow{}
	for _, p := range st.savedRows {
		savedByID[p.PatchID] = p
	}
	changes := 0
	for i := range rows {
		p := &rows[i]
		saved, ok := savedByID[p.PatchID]
		p.Edited = p.PatchID == 0 || !ok || p.Removed || !samePatch(*p, saved) || (saved.VolumeID != volumeID)
		if p.Edited {
			changes++
		}
		p.NeedsRestart = false
		if st.data.Level == pages.PatchesEditorLevelDeployment && st.liveStart > 0 {
			p.NeedsRestart = p.Edited || st.updatedAt[p.PatchID] > st.liveStart
		}
	}
	if changes == 0 && !sameOrder(rows, st.savedRows) {
		changes = 1
	}
	st.data.Patches = rows
	st.data.VolumeID = volumeID
	st.data.Frame.Changes = changes
	st.data.NeedsRestart = st.liveStart > 0 && st.savedNewerThanStart()
	if st.data.Level == pages.PatchesEditorLevelDeployment {
		st.data.Preview = buildPatchPreview(st.data, st.configRows, rows)
	} else {
		st.data.Preview = buildPatchPreview(st.data, rows, nil)
	}
}

// savedNewerThanStart reports a saved patch of this file changed after the
// running session started. Deletions leave no timestamp and are missed.
func (st *patchesEditorState) savedNewerThanStart() bool {
	if st.configUpdated > st.liveStart {
		return true
	}
	for _, t := range st.updatedAt {
		if t > st.liveStart {
			return true
		}
	}
	return false
}

func samePatch(a, b pages.PatchEditorRow) bool {
	return a.Content == b.Content && a.Format == b.Format && a.Disabled == b.Disabled &&
		a.Label == b.Label && a.PathOverride == b.PathOverride
}

func sameOrder(rows, saved []pages.PatchEditorRow) bool {
	var ids []int64
	for _, p := range rows {
		if !p.Removed {
			ids = append(ids, p.PatchID)
		}
	}
	if len(ids) != len(saved) {
		return false
	}
	for i, p := range saved {
		if ids[i] != p.PatchID {
			return false
		}
	}
	return true
}

// patchesEditorFrame is the clean EditorFrame for a patch scope.
func patchesEditorFrame(scope patchEditorScope) components.EditorFrameData {
	editorURL := scope.editorURL(scope.StrategyID)
	return components.EditorFrameData{
		Scope:      fmt.Sprintf("%s:%d:patches:%d", scope.Level, scope.entityID(), scope.StrategyID),
		SaveURL:    editorURL,
		DiscardURL: editorURL,
		State:      components.EditorClean,
	}
}

// applyPatchesEditorOp applies a draft-only op: add, move, key rows, the
// rows/text switch, or a preview refresh. It returns the new selection.
func applyPatchesEditorOp(rows []pages.PatchEditorRow, op, selected, fileKind string) ([]pages.PatchEditorRow, string) {
	if op == pages.PatchesPreviewOp {
		return rows, selected
	}
	if op == "add" {
		op = components.ListOpValue(pages.PatchesListName, components.ListOpAdd, 0)
	}
	if rest, ok := strings.CutPrefix(op, "mode:"); ok {
		idx, mode, _ := strings.Cut(rest, ":")
		i, err := strconv.Atoi(idx)
		if err != nil || i < 0 || i >= len(rows) {
			return rows, selected
		}
		rows = append([]pages.PatchEditorRow(nil), rows...)
		setPatchMode(&rows[i], mode == "rows")
		return rows, pages.PatchItemKey(i, rows[i])
	}
	lop, ok := components.ParseListOp(op)
	if !ok {
		return rows, selected
	}
	if lop.List == pages.PatchesListName {
		orders := patchOrders(rows)
		out, sel := components.ApplyListOp(rows, lop, func() pages.PatchEditorRow {
			p := pages.PatchEditorRow{Order: nextPatchOrder(rows)}
			if fileKind == "properties" {
				p.RowsMode = true
				p.Rows = []pages.PatchKV{{}}
			}
			return p
		})
		if lop.Kind == components.ListOpUp || lop.Kind == components.ListOpDown {
			// Moves keep the scope's order values, reassigned by position.
			for i := range out {
				out[i].Order = orders[i]
			}
		}
		if sel >= 0 && sel < len(out) {
			selected = pages.PatchItemKey(sel, out[sel])
		}
		return out, selected
	}
	for i := range rows {
		if lop.List != pages.PatchRowsListName(i) || !rows[i].RowsMode {
			continue
		}
		rows = append([]pages.PatchEditorRow(nil), rows...)
		rows[i].Rows, _ = components.ApplyListOp(rows[i].Rows, lop, func() pages.PatchKV { return pages.PatchKV{} })
		rows[i].Content = pages.PropertiesContent(rows[i].Rows, rows[i].TrailingNewline)
		return rows, pages.PatchItemKey(i, rows[i])
	}
	return rows, selected
}

// patchOrders are the draft's order values sorted ascending.
func patchOrders(rows []pages.PatchEditorRow) []int32 {
	out := make([]int32, len(rows))
	for i, p := range rows {
		out[i] = p.Order
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	return out
}

// setPatchMode switches a patch between rows and text; rows are offered
// only when the text round-trips through them unchanged.
func setPatchMode(p *pages.PatchEditorRow, rowsMode bool) {
	if !rowsMode {
		p.RowsMode = false
		p.Rows = nil
		return
	}
	if p.RowsMode {
		return
	}
	rows, trailing, ok := pages.PropertiesRows(p.Content)
	if !ok {
		return
	}
	p.RowsMode, p.Rows, p.TrailingNewline = true, rows, trailing
}

var patchAPIFieldKey = regexp.MustCompile(`^patches\[(\d+)\](?:\.(\w+))?$`)

// remapPatchFieldErrors rewrites API field paths (indexed over the saved,
// non-removed patches) to the editor's input names.
func remapPatchFieldErrors(errs []components.FieldError, rows []pages.PatchEditorRow) []components.FieldError {
	var draftIdx []int
	for i, p := range rows {
		if !p.Removed {
			draftIdx = append(draftIdx, i)
		}
	}
	out := make([]components.FieldError, 0, len(errs))
	for _, e := range errs {
		if m := patchAPIFieldKey.FindStringSubmatch(e.Field); m != nil {
			if k, err := strconv.Atoi(m[1]); err == nil && k < len(draftIdx) {
				field := strings.TrimPrefix(m[2], "patch_")
				switch field {
				case "":
					field = "content"
				case "volume_id":
					// The volume is picked once for the whole file.
					e.Field = "volume_id"
					out = append(out, e)
					continue
				}
				e.Field = pages.PatchFieldName(draftIdx[k], field)
			}
		}
		out = append(out, e)
	}
	return out
}

// renderPatchesEditor writes the form (plus the header version) for htmx
// requests, else the page.
func (app *App) renderPatchesEditor(w http.ResponseWriter, r *http.Request, data pages.PatchesEditorData) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := pages.PatchesEditorFragment(data).Render(r.Context(), w); err != nil {
			log.Printf("ERROR: render patch editor form: %v", err)
		}
		return
	}
	title := data.FileName + " - " + data.OwnerName
	if err := RenderTempl(w, r, title, pages.PatchesEditorPage(data)); err != nil {
		log.Printf("ERROR: render patch editor page: %v", err)
	}
}

// errPatchesEditorNotFound marks a scope whose owner or file does not exist.
var errPatchesEditorNotFound = errors.New("patch editor: not found")

func writePatchesEditorLoadError(w http.ResponseWriter, r *http.Request, scope patchEditorScope, err error) {
	if errors.Is(err, errPatchesEditorNotFound) {
		writeEditorToastError(w, r, http.StatusNotFound, "This file or its owner no longer exists.")
		return
	}
	log.Printf("ERROR: load patch editor (strategy %d, %s %d): %v", scope.StrategyID, scope.apiLevel(), scope.entityID(), err)
	writeEditorLoadError(w, r, "Could not load the saved patches. Try again in a moment.")
}

// loadPatchesEditor builds the editor for a scope: owner, file list,
// volumes, the saved scope, the layers around it and the restart state.
// full adds the page chrome (file counts, deployments, header and rail).
// A zero StrategyID resolves to the first file. On error the returned
// state carries whatever loaded.
func (app *App) loadPatchesEditor(ctx context.Context, scope *patchEditorScope, full bool) (*patchesEditorState, error) {
	st := &patchesEditorState{updatedAt: map[int64]int64{}}
	user := htmxauth.GetUser(ctx)
	data := &st.data
	data.Level = scope.Level
	data.Workspace = components.WorkspaceData{
		Layout: components.LayoutData{User: user},
		Active: components.SectionGames,
	}

	var cfg *manmanpb.GameConfig
	var sgc *manmanpb.ServerGameConfig
	if scope.Level == pages.PatchesEditorLevelDeployment {
		var err error
		sgc, err = app.fetchSGC(ctx, scope.SGCID)
		if err != nil || sgc == nil {
			return st, fmt.Errorf("%w: deployment %d", errPatchesEditorNotFound, scope.SGCID)
		}
		cfg, err = app.fetchGameConfig(ctx, sgc.GetGameConfigId())
		if err != nil || cfg == nil {
			return st, fmt.Errorf("%w: config %d", errPatchesEditorNotFound, sgc.GetGameConfigId())
		}
		scope.ConfigID = cfg.GetConfigId()
		scope.GameID = cfg.GetGameId()
		data.ServerName = fmt.Sprintf("server %d", sgc.GetServerId())
		if resp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: sgc.GetServerId()}); err == nil && resp.GetServer() != nil {
			data.ServerName = resp.GetServer().GetName()
		} else if err != nil {
			log.Printf("WARNING: patch editor: get server %d: %v", sgc.GetServerId(), err)
		}
		data.OwnerName = fmt.Sprintf("%s on %s", cfg.GetName(), data.ServerName)
	} else {
		var err error
		cfg, err = app.fetchGameConfig(ctx, scope.ConfigID)
		if err != nil || cfg == nil || cfg.GetGameId() != scope.GameID {
			return st, fmt.Errorf("%w: config %d", errPatchesEditorNotFound, scope.ConfigID)
		}
		data.OwnerName = cfg.GetName()
	}
	data.GameID, data.ConfigID, data.SGCID = scope.GameID, scope.ConfigID, scope.SGCID
	data.ConfigName = cfg.GetName()

	gameName := fmt.Sprintf("Game %d", scope.GameID)
	if game, err := app.grpc.GetGame(ctx, scope.GameID); err == nil && game != nil {
		gameName = game.GetName()
	} else if err != nil {
		log.Printf("WARNING: patch editor: get game %d: %v", scope.GameID, err)
	}
	data.Path = []components.LevelPathItem{
		{Level: components.LevelGame, Name: gameName, URL: components.GamePageURL(scope.GameID)},
		{Level: components.LevelConfig, Name: cfg.GetName(), URL: components.ConfigPageURL(scope.GameID, scope.ConfigID)},
	}
	if sgc != nil {
		data.Path = append(data.Path, components.LevelPathItem{Level: components.LevelDeployment, Name: data.ServerName, URL: components.DeploymentPageURL(scope.SGCID)})
	}
	data.Path = append(data.Path, components.LevelPathItem{Name: "Config files"})

	resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: scope.GameID})
	if err != nil {
		return st, fmt.Errorf("list configuration strategies: %w", err)
	}
	strategies := map[int64]*manmanpb.ConfigurationStrategy{}
	for _, s := range resp.GetStrategies() {
		strategies[s.GetStrategyId()] = s
	}
	files := configFileEntries(resp.GetStrategies())
	if scope.StrategyID == 0 && len(files) > 0 {
		scope.StrategyID = files[0].StrategyID
	}
	var active *pages.ConfigFileEntry
	for i, f := range files {
		isActive := f.StrategyID == scope.StrategyID
		if isActive {
			active = &files[i]
		}
		data.Files = append(data.Files, pages.PatchEditorFile{
			StrategyID:       f.StrategyID,
			Name:             f.Name,
			TargetPath:       f.TargetPath,
			Format:           f.Format,
			URL:              scope.editorURL(f.StrategyID),
			Active:           isActive,
			FromGameTemplate: f.FromGameTemplate,
		})
	}
	if active == nil {
		if scope.StrategyID == 0 {
			return st, fmt.Errorf("%w: game %d has no config files", errPatchesEditorNotFound, scope.GameID)
		}
		return st, fmt.Errorf("%w: file %d", errPatchesEditorNotFound, scope.StrategyID)
	}
	data.StrategyID = active.StrategyID
	data.FileName = active.Name
	data.TargetPath = active.TargetPath
	data.FileKind = active.Format
	data.FileFormat = patchParseFormat(active.Format)
	data.BaseTemplate = strategies[active.StrategyID].GetBaseTemplate()
	data.Workspace.Layout.Title = active.Name + " - " + data.OwnerName
	data.Frame = patchesEditorFrame(*scope)

	vols, err := app.grpc.ListGameConfigVolumes(ctx, scope.ConfigID)
	if err != nil {
		log.Printf("WARNING: patch editor: list volumes of config %d: %v", scope.ConfigID, err)
	}
	for _, v := range vols {
		data.Volumes = append(data.Volumes, pages.PatchEditorVolume{
			VolumeID: v.GetVolumeId(),
			Name:     fmt.Sprintf("%s (%s)", v.GetName(), v.GetContainerPath()),
		})
	}

	saved, err := app.grpc.GetConfigurationPatchScope(ctx, scope.StrategyID, scope.apiLevel(), scope.entityID())
	if err != nil {
		return st, fmt.Errorf("get patch scope: %w", err)
	}
	st.saved = saved
	st.savedRows = patchRowsFromProto(saved.GetPatches(), data.FileKind)
	data.Frame.Version = saved.GetVersion()

	if sgc != nil {
		app.loadDeploymentPatchLayers(ctx, *scope, st, sgc, cfg, full)
	}
	if full {
		app.loadPatchFileCounts(ctx, *scope, data, vols)
		if sgc == nil {
			app.loadConfigPatchDeployments(ctx, *scope, st)
		}
	}
	return st, nil
}

// loadDeploymentPatchLayers fills the deployment-level editor's read-only
// config layer and restart state, and with full the shared header and rail.
func (app *App) loadDeploymentPatchLayers(ctx context.Context, scope patchEditorScope, st *patchesEditorState, sgc *manmanpb.ServerGameConfig, cfg *manmanpb.GameConfig, full bool) {
	if cs, err := app.grpc.GetConfigurationPatchScope(ctx, scope.StrategyID, manman.PatchLevelGameConfig, scope.ConfigID); err != nil {
		log.Printf("WARNING: patch editor: config patches of file %d (config %d): %v", scope.StrategyID, scope.ConfigID, err)
	} else {
		st.configRows = patchRowsFromProto(cs.GetPatches(), st.data.FileKind)
		for i, p := range st.configRows {
			st.data.ConfigLayer = append(st.data.ConfigLayer, patchLayerRow(i, p, nil))
		}
	}
	app.refreshPatchTimes(ctx, scope, st)

	var live *manmanpb.Session
	if full {
		v, err := app.loadDeploymentView(ctx, sgc, cfg)
		if err != nil {
			log.Printf("WARNING: patch editor: deployment %d header: %v", scope.SGCID, err)
		} else {
			live = v.live
			st.data.HasHeader = true
			st.data.Header = v.header()
			backups, _, err := app.deploymentBackups(ctx, scope.SGCID, scope.ConfigID)
			if err != nil {
				log.Printf("WARNING: patch editor: deployment %d last backup: %v", scope.SGCID, err)
			}
			st.data.Rail = v.rail(pages.DeploymentOverview{Backups: backups}, htmxauth.GetUser(ctx))
		}
	} else {
		var err error
		if live, err = app.getLiveSession(ctx, scope.SGCID); err != nil {
			log.Printf("WARNING: patch editor: deployment %d live session: %v", scope.SGCID, err)
		}
	}
	if live != nil && live.GetStatus() == "running" {
		st.data.Running = true
		st.liveStart = live.GetStartedAt()
	}
}

// refreshPatchTimes reloads the last-save times of this file's patches at
// the edited level and, for a deployment, the config level.
func (app *App) refreshPatchTimes(ctx context.Context, scope patchEditorScope, st *patchesEditorState) {
	if scope.Level != pages.PatchesEditorLevelDeployment {
		return
	}
	st.updatedAt = map[int64]int64{}
	st.configUpdated = 0
	strategyID := scope.StrategyID
	for _, lvl := range []struct {
		level  string
		entity int64
	}{{manman.PatchLevelServerGameConfig, scope.SGCID}, {manman.PatchLevelGameConfig, scope.ConfigID}} {
		level, entity := lvl.level, lvl.entity
		resp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{StrategyId: &strategyID, PatchLevel: &level, EntityId: &entity})
		if err != nil {
			log.Printf("WARNING: patch editor: patch times (%s %d): %v", level, entity, err)
			continue
		}
		for _, p := range resp.GetPatches() {
			if level == manman.PatchLevelServerGameConfig {
				st.updatedAt[p.GetPatchId()] = p.GetUpdatedAt()
			} else if p.GetUpdatedAt() > st.configUpdated {
				st.configUpdated = p.GetUpdatedAt()
			}
		}
	}
}

// loadPatchFileCounts groups the file switcher by volume and counts each
// file's saved patches per level.
func (app *App) loadPatchFileCounts(ctx context.Context, scope patchEditorScope, data *pages.PatchesEditorData, vols []*manmanpb.GameConfigVolume) {
	type counts struct {
		config, deployment int
		volumeID           int64
	}
	byFile := map[int64]*counts{}
	get := func(id int64) *counts {
		if byFile[id] == nil {
			byFile[id] = &counts{}
		}
		return byFile[id]
	}
	levels := []struct {
		level  string
		entity int64
	}{{manman.PatchLevelGameConfig, scope.ConfigID}}
	if scope.Level == pages.PatchesEditorLevelDeployment {
		levels = append(levels, struct {
			level  string
			entity int64
		}{manman.PatchLevelServerGameConfig, scope.SGCID})
	}
	for _, lvl := range levels {
		level, entity := lvl.level, lvl.entity
		resp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{PatchLevel: &level, EntityId: &entity})
		if err != nil {
			log.Printf("WARNING: patch editor: patch counts (%s %d): %v", level, entity, err)
			continue
		}
		for _, p := range resp.GetPatches() {
			c := get(p.GetStrategyId())
			if level == manman.PatchLevelGameConfig {
				c.config++
			} else {
				c.deployment++
			}
			if c.volumeID == 0 {
				c.volumeID = p.GetVolumeId()
			}
		}
	}
	for i := range data.Files {
		f := &data.Files[i]
		c := get(f.StrategyID)
		f.ConfigPatches, f.DeploymentPatches = c.config, c.deployment
		if v := patchFileVolume(f.TargetPath, c.volumeID, vols); v != nil {
			f.Group, f.GroupPath = v.GetName(), v.GetContainerPath()
		}
	}
}

// patchFileVolume is the volume a file lands in: the one its patches
// target, else the volume whose mount holds its path.
func patchFileVolume(target string, volumeID int64, vols []*manmanpb.GameConfigVolume) *manmanpb.GameConfigVolume {
	var best *manmanpb.GameConfigVolume
	for _, v := range vols {
		if volumeID != 0 && v.GetVolumeId() == volumeID {
			return v
		}
		mount := path.Clean(v.GetContainerPath())
		if !strings.HasPrefix(mount, "/") {
			continue
		}
		if mount == "/" || strings.HasPrefix(path.Clean(target), mount+"/") {
			if best == nil || len(mount) > len(path.Clean(best.GetContainerPath())) {
				best = v
			}
		}
	}
	return best
}

// loadConfigPatchDeployments lists the config's deployments for the
// "Applies on next start" card and their own patches on this file.
func (app *App) loadConfigPatchDeployments(ctx context.Context, scope patchEditorScope, st *patchesEditorState) {
	all, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: patch editor: deployments of config %d: %v", scope.ConfigID, err)
		return
	}
	names := map[int64]string{}
	if servers, err := app.grpc.ListServers(ctx); err == nil {
		for _, s := range servers {
			names[s.GetServerId()] = s.GetName()
		}
	} else {
		log.Printf("WARNING: patch editor: list servers: %v", err)
	}
	strategyID := scope.StrategyID
	level := manman.PatchLevelServerGameConfig
	patchesBySGC := map[int64][]*manmanpb.ConfigurationPatch{}
	var newest int64
	if resp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{StrategyId: &strategyID, PatchLevel: &level}); err == nil {
		for _, p := range resp.GetPatches() {
			patchesBySGC[p.GetEntityId()] = append(patchesBySGC[p.GetEntityId()], p)
		}
	} else {
		log.Printf("WARNING: patch editor: deployment patches of file %d: %v", strategyID, err)
	}
	cfgLevel := manman.PatchLevelGameConfig
	configID := scope.ConfigID
	if resp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{StrategyId: &strategyID, PatchLevel: &cfgLevel, EntityId: &configID}); err == nil {
		for _, p := range resp.GetPatches() {
			newest = max(newest, p.GetUpdatedAt())
		}
	} else {
		log.Printf("WARNING: patch editor: config patch times of file %d: %v", strategyID, err)
	}

	configKeys := map[string]bool{}
	for _, p := range st.savedRows {
		if !p.Disabled {
			for _, kv := range propertiesPairs(p.Content) {
				configKeys[kv.Key] = true
			}
		}
	}
	for _, sgc := range all {
		if sgc.GetGameConfigId() != scope.ConfigID {
			continue
		}
		id := sgc.GetServerGameConfigId()
		name := names[sgc.GetServerId()]
		if name == "" {
			name = fmt.Sprintf("server %d", sgc.GetServerId())
		}
		sessions, err := app.grpc.ListSessionsWithFilters(ctx, &manmanpb.ListSessionsRequest{ServerGameConfigId: id, PageSize: 20})
		if err != nil {
			log.Printf("WARNING: patch editor: sessions of deployment %d: %v", id, err)
		}
		latest := components.LatestSession(sessions)
		own := patchesBySGC[id]
		sort.SliceStable(own, func(a, b int) bool { return own[a].GetPatchOrder() < own[b].GetPatchOrder() })
		changed := newest
		for _, p := range own {
			changed = max(changed, p.GetUpdatedAt())
		}
		status := pages.TreeDeploymentStatus(latest)
		st.data.Deployments = append(st.data.Deployments, pages.PatchDeploymentStart{
			Name:         name,
			URL:          components.DeploymentPageURL(id),
			Status:       status,
			NeedsRestart: latest.GetStatus() == "running" && latest.GetStartedAt() > 0 && changed > latest.GetStartedAt(),
		})
		if len(own) == 0 {
			continue
		}
		layer := pages.PatchDeploymentLayer{Name: name, URL: components.DeploymentPatchesEditorURL(id, strategyID)}
		for i, p := range own {
			row := pages.PatchEditorRow{Content: p.GetPatchContent(), Format: p.GetPatchFormat()}
			layer.Patches = append(layer.Patches, patchLayerRow(i, row, configKeys))
		}
		st.data.DeploymentLayers = append(st.data.DeploymentLayers, layer)
	}
	sort.SliceStable(st.data.Deployments, func(i, j int) bool { return st.data.Deployments[i].Name < st.data.Deployments[j].Name })
	sort.SliceStable(st.data.DeploymentLayers, func(i, j int) bool {
		return st.data.DeploymentLayers[i].Name < st.data.DeploymentLayers[j].Name
	})
}

// patchLayerRow summarises a patch read-only; lowerKeys marks the
// properties keys it overrides.
func patchLayerRow(i int, p pages.PatchEditorRow, lowerKeys map[string]bool) pages.PatchLayerRow {
	label := fmt.Sprintf("Patch %d", i+1)
	if p.Label != "" {
		label += " · " + p.Label
	}
	row := pages.PatchLayerRow{Label: label, Disabled: p.Disabled}
	for _, line := range strings.Split(strings.TrimRight(p.Content, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(row.Lines) == 6 {
			row.Lines = append(row.Lines, "…")
			break
		}
		row.Lines = append(row.Lines, line)
	}
	for _, kv := range propertiesPairs(p.Content) {
		if lowerKeys[kv.Key] {
			row.Conflicts = append(row.Conflicts, kv.Key)
		}
	}
	return row
}

// editorURL is this scope's editor for another file.
func (s patchEditorScope) editorURL(strategyID int64) string {
	if s.Level == pages.PatchesEditorLevelDeployment {
		return components.DeploymentPatchesEditorURL(s.SGCID, strategyID)
	}
	return components.ConfigPatchesEditorURL(s.GameID, s.ConfigID, strategyID)
}

// patchParseFormat is the parse-checked format of a file format, or "".
func patchParseFormat(format string) string {
	switch strings.ToLower(format) {
	case "json":
		return "json"
	case "yaml", "yml":
		return "yaml"
	}
	return format
}

// postedScopeVolume is the volume picked for the whole file; drafts without
// the picker keep the volume their patches already share.
func postedScopeVolume(form url.Values, rows []pages.PatchEditorRow) int64 {
	if v := form.Get("volume_id"); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			return id
		}
	}
	return scopeVolumeID(rows)
}

// parsePatchDraft reads the posted patch list, preserving content bytes.
// Rows-mode patches are rebuilt from their key/value rows.
func parsePatchDraft(form url.Values) ([]pages.PatchEditorRow, error) {
	count, err := strconv.Atoi(form.Get("patch_count"))
	if err != nil || count < 0 {
		return nil, errors.New("invalid patch_count")
	}
	rows := make([]pages.PatchEditorRow, 0, count)
	for i := 0; i < count; i++ {
		field := func(name string) string { return form.Get(pages.PatchFieldName(i, name)) }
		row := pages.PatchEditorRow{
			Format:       field("format"),
			Label:        field("label"),
			PathOverride: field("path_override"),
			Disabled:     field("disabled") == "true",
			Removed:      field("remove") == "true",
			CRLF:         field("crlf") == "true",
		}
		if v := field("id"); v != "" {
			if row.PatchID, err = strconv.ParseInt(v, 10, 64); err != nil {
				return nil, fmt.Errorf("invalid patch %d id", i+1)
			}
		}
		if v := strings.TrimSpace(field("order")); v != "" {
			order, err := strconv.ParseInt(v, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("invalid patch %d order", i+1)
			}
			row.Order = int32(order)
		}
		if v := field("volume_id"); v != "" {
			if row.VolumeID, err = strconv.ParseInt(v, 10, 64); err != nil {
				return nil, fmt.Errorf("invalid patch %d volume", i+1)
			}
		}
		if field("mode") == "rows" {
			n, err := strconv.Atoi(field("row_count"))
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid patch %d key rows", i+1)
			}
			row.RowsMode = true
			row.TrailingNewline = field("trailing_nl") == "true"
			for k := 0; k < n; k++ {
				row.Rows = append(row.Rows, pages.PatchKV{
					Key:   form.Get(pages.PatchRowFieldName(i, k, "key")),
					Value: form.Get(pages.PatchRowFieldName(i, k, "value")),
				})
			}
			row.Content = pages.PropertiesContent(row.Rows, row.TrailingNewline)
			rows = append(rows, row)
			continue
		}
		// Content is taken as posted; only browser CRLF line breaks are
		// folded back when the saved content had none.
		row.Content = form.Get(pages.PatchFieldName(i, "content"))
		if !row.CRLF {
			row.Content = strings.ReplaceAll(row.Content, "\r\n", "\n")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// patchRowsFromProto converts a saved scope's patches into editor rows,
// in application order. Properties patches open as key/value rows when
// their text survives the round trip.
func patchRowsFromProto(patches []*manmanpb.ScopedConfigurationPatch, fileKind string) []pages.PatchEditorRow {
	rows := make([]pages.PatchEditorRow, 0, len(patches))
	for _, p := range patches {
		row := pages.PatchEditorRow{
			PatchID:      p.GetPatchId(),
			Content:      p.GetPatchContent(),
			Format:       p.GetPatchFormat(),
			Order:        p.GetPatchOrder(),
			Disabled:     p.GetDisabled(),
			Label:        p.GetLabel(),
			VolumeID:     p.GetVolumeId(),
			PathOverride: p.GetPathOverride(),
			CRLF:         strings.Contains(p.GetPatchContent(), "\r\n"),
		}
		if fileKind == "properties" && row.Content != "" {
			setPatchMode(&row, true)
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	return rows
}

// patchRowsToProto converts a draft into the scope save's patch list,
// leaving out rows marked for deletion. Every patch targets volumeID.
func patchRowsToProto(rows []pages.PatchEditorRow, volumeID int64) []*manmanpb.ScopedConfigurationPatch {
	out := make([]*manmanpb.ScopedConfigurationPatch, 0, len(rows))
	for _, p := range rows {
		if p.Removed {
			continue
		}
		out = append(out, &manmanpb.ScopedConfigurationPatch{
			PatchId:      p.PatchID,
			PatchContent: p.Content,
			PatchFormat:  p.Format,
			PatchOrder:   p.Order,
			Disabled:     p.Disabled,
			Label:        p.Label,
			VolumeId:     volumeID,
			PathOverride: p.PathOverride,
		})
	}
	return out
}

// patchContentParseFormat is the structured format a patch's text must
// parse as, or "" when it is not checked.
func patchContentParseFormat(p pages.PatchEditorRow, fileFormat string) string {
	switch p.Format {
	case manman.PatchFormatJSONPatch, manman.PatchFormatJSONMergePatch:
		return "json"
	case manman.PatchFormatYAMLMerge:
		return "yaml"
	case "":
		return fileFormat
	}
	return patchParseFormat(p.Format)
}

// patchParseErrors rejects enabled JSON or YAML patches that do not parse,
// before anything is sent to the API.
func patchParseErrors(rows []pages.PatchEditorRow, format string) []components.FieldError {
	var errs []components.FieldError
	for i, p := range rows {
		if p.Removed || p.Disabled || strings.TrimSpace(p.Content) == "" {
			continue
		}
		f := patchContentParseFormat(p, format)
		var v any
		var err error
		switch f {
		case "json":
			err = json.Unmarshal([]byte(p.Content), &v)
		case "yaml":
			err = yaml.Unmarshal([]byte(p.Content), &v)
		default:
			continue
		}
		if err != nil {
			errs = append(errs, components.FieldError{
				Field:   pages.PatchFieldName(i, "content"),
				Message: fmt.Sprintf("patch %d is not valid %s: %v", i+1, strings.ToUpper(f), err),
			})
		}
	}
	return errs
}

// nextPatchOrder is one past the highest drafted order.
func nextPatchOrder(rows []pages.PatchEditorRow) int32 {
	var max int32
	for _, p := range rows {
		if p.Order > max {
			max = p.Order
		}
	}
	return max + 1
}

// scopeVolumeID is the target volume the draft's patches already share, so
// a new patch agrees with them.
func scopeVolumeID(rows []pages.PatchEditorRow) int64 {
	for _, p := range rows {
		if !p.Removed && p.VolumeID != 0 {
			return p.VolumeID
		}
	}
	return 0
}

// renderPatchScopeText renders a conflicting scope's saved patches for the
// read-only conflict view.
func renderPatchScopeText(v any) string {
	scope, ok := v.(*manmanpb.ConfigurationPatchScope)
	if !ok || scope == nil {
		return ""
	}
	rows := patchRowsFromProto(scope.GetPatches(), "")
	if len(rows) == 0 {
		return "(no patches)"
	}
	var b strings.Builder
	for i, p := range rows {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "# Patch %d (order %d)", i+1, p.Order)
		if p.Label != "" {
			fmt.Fprintf(&b, " %s", p.Label)
		}
		if p.Disabled {
			b.WriteString(" [disabled]")
		}
		if p.VolumeID != 0 || p.PathOverride != "" {
			fmt.Fprintf(&b, " -> volume %d %s", p.VolumeID, p.PathOverride)
		}
		b.WriteString("\n")
		b.WriteString(p.Content)
	}
	return b.String()
}

// propertiesPairs reads key/value pairs the way the host renderer does:
// "=" or ":" separates, "#" and "!" start comments, both sides trimmed.
func propertiesPairs(content string) []pages.PatchKV {
	var out []pages.PatchKV
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		i := strings.IndexAny(line, "=:")
		if i < 0 {
			continue
		}
		out = append(out, pages.PatchKV{Key: strings.TrimSpace(line[:i]), Value: strings.TrimSpace(line[i+1:])})
	}
	return out
}

// previewLayer is one enabled patch applied by the preview, in order.
type previewLayer struct {
	source string
	level  components.Level
	row    pages.PatchEditorRow
}

// buildPatchPreview renders the file from its base template, the lower
// layer's saved patches and the edited draft, as the host renderer would,
// marking each line with the patch that set it. Patches that do not parse
// are left out and named.
func buildPatchPreview(data pages.PatchesEditorData, lower, edited []pages.PatchEditorRow) pages.PatchPreview {
	var layers []previewLayer
	add := func(rows []pages.PatchEditorRow, level components.Level, prefix string) {
		for i, p := range rows {
			if p.Removed || p.Disabled || strings.TrimSpace(p.Content) == "" {
				continue
			}
			layers = append(layers, previewLayer{source: fmt.Sprintf("%sP%d", prefix, i+1), level: level, row: p})
		}
	}
	add(lower, components.LevelConfig, "")
	if data.Level == pages.PatchesEditorLevelDeployment {
		add(edited, components.LevelDeployment, data.ServerName+" ")
	}

	var pv pages.PatchPreview
	if data.BaseTemplate == "" {
		pv.Note = "No base template: only patched values are shown. The rest comes from the file already on each deployment's volume."
	}
	if data.Level == pages.PatchesEditorLevelConfig {
		if pv.Note != "" {
			pv.Note += " "
		}
		pv.Note += "Deployment patches apply on top of this, per deployment."
	}
	switch data.FileKind {
	case "properties":
		previewProperties(&pv, data.BaseTemplate, layers)
	case "json", "yaml":
		previewStructured(&pv, data.FileKind, data.BaseTemplate, layers)
	default:
		pv.Unavailable = fmt.Sprintf("No preview for %s files. The file is rendered when a session starts.", data.FileKind)
	}
	return pv
}

func previewProperties(pv *pages.PatchPreview, base string, layers []previewLayer) {
	type entry struct {
		value, source string
		level         components.Level
	}
	values := map[string]entry{}
	for _, kv := range propertiesPairs(base) {
		values[kv.Key] = entry{value: kv.Value}
	}
	for _, l := range layers {
		for _, kv := range propertiesPairs(l.row.Content) {
			values[kv.Key] = entry{value: kv.Value, source: l.source, level: l.level}
		}
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		e := values[k]
		pv.Lines = append(pv.Lines, pages.PatchPreviewLine{Number: i + 1, Text: k + "=" + e.value, Source: e.source, Level: e.level})
	}
	if len(pv.Lines) > 0 {
		pv.Note = strings.TrimSpace(pv.Note + " Merging rewrites the whole file: keys are sorted and comments are dropped.")
	}
}

// previewStructured merges JSON or YAML patches (merge objects, or JSON
// Patch ops) and attributes each top-level member to its last writer.
func previewStructured(pv *pages.PatchPreview, kind, base string, layers []previewLayer) {
	unmarshal := func(s string, v *any) error {
		if kind == "yaml" {
			return yaml.Unmarshal([]byte(s), v)
		}
		return json.Unmarshal([]byte(s), v)
	}
	var doc any = map[string]any{}
	if strings.TrimSpace(base) != "" {
		var b any
		if err := unmarshal(base, &b); err != nil {
			pv.Unavailable = "The game's base template does not parse: " + err.Error()
			return
		}
		doc = b
	}
	if doc == nil {
		doc = map[string]any{}
	}
	sources := map[string]previewLayer{}
	for _, l := range layers {
		if kind == "json" && l.row.Format == manman.PatchFormatJSONPatch {
			next, touched, err := applyPreviewJSONPatch(doc, l.row.Content)
			if err != nil {
				pv.Omitted = append(pv.Omitted, fmt.Sprintf("%s is left out of the preview: %v", l.source, err))
				continue
			}
			doc = next
			for _, t := range touched {
				sources[t] = l
			}
			continue
		}
		var patch any
		if err := unmarshal(l.row.Content, &patch); err != nil {
			pv.Omitted = append(pv.Omitted, fmt.Sprintf("%s is left out of the preview until it is valid %s.", l.source, strings.ToUpper(kind)))
			continue
		}
		doc = mergePreview(doc, patch)
		if m, ok := patch.(map[string]any); ok {
			for k := range m {
				sources[k] = l
			}
		} else {
			sources[""] = l
		}
	}
	var text string
	if kind == "yaml" {
		b, err := yaml.Marshal(doc)
		if err != nil {
			pv.Unavailable = "The preview could not be rendered: " + err.Error()
			return
		}
		text = strings.TrimRight(string(b), "\n")
	} else {
		b, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			pv.Unavailable = "The preview could not be rendered: " + err.Error()
			return
		}
		text = string(b)
	}
	member := ""
	for i, line := range strings.Split(text, "\n") {
		if k, ok := topLevelMember(kind, line, &member); ok {
			member = k
		}
		l, ok := sources[member]
		if !ok {
			l, ok = sources[""]
		}
		out := pages.PatchPreviewLine{Number: i + 1, Text: line}
		if ok {
			out.Source, out.Level = l.source, l.level
		}
		pv.Lines = append(pv.Lines, out)
	}
}

// topLevelMember reports the top-level key or array index a rendered line
// starts; index counts array elements across calls through cur.
func topLevelMember(kind, line string, cur *string) (string, bool) {
	if kind == "yaml" {
		if line != "" && line[0] != ' ' && line[0] != '-' && line[0] != '#' {
			if k, _, ok := strings.Cut(line, ":"); ok {
				return strings.Trim(k, `"'`), true
			}
		}
		return "", false
	}
	if !strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "   ") {
		return "", false
	}
	body := strings.TrimPrefix(line, "  ")
	if strings.HasPrefix(body, `"`) {
		if end := strings.Index(body[1:], `":`); end >= 0 {
			return body[1 : end+1], true
		}
	}
	if body == "}" || body == "]" || body == "}," || body == "]," {
		return "", false
	}
	// An array element: number elements in order.
	n := 0
	if *cur != "" {
		if v, err := strconv.Atoi(*cur); err == nil {
			n = v + 1
		}
	}
	return strconv.Itoa(n), true
}

// mergePreview is RFC 7386 merge, as the host renderer applies it.
func mergePreview(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	out := map[string]any{}
	if t, ok := target.(map[string]any); ok {
		for k, v := range t {
			out[k] = v
		}
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = mergePreview(out[k], v)
	}
	return out
}

// applyPreviewJSONPatch applies add/replace/remove ops and returns the
// top-level members they touched.
func applyPreviewJSONPatch(doc any, content string) (any, []string, error) {
	var ops []struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value any    `json:"value"`
	}
	if err := json.Unmarshal([]byte(content), &ops); err != nil {
		return doc, nil, fmt.Errorf("not valid JSON Patch ops: %v", err)
	}
	var touched []string
	for _, op := range ops {
		tokens := jsonPointerTokens(op.Path)
		if len(tokens) > 0 {
			t := tokens[0]
			if arr, ok := doc.([]any); ok && t == "-" {
				t = strconv.Itoa(len(arr))
			}
			touched = append(touched, t)
		}
		next, err := pointerOp(doc, tokens, op.Op, op.Value)
		if err != nil {
			return doc, nil, fmt.Errorf("op %s %s: %v", op.Op, op.Path, err)
		}
		doc = next
	}
	return doc, touched, nil
}

func jsonPointerTokens(p string) []string {
	if p == "" || p == "/" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, s := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}
	return parts
}

func pointerOp(node any, tokens []string, op string, value any) (any, error) {
	if len(tokens) == 0 {
		if op == "remove" {
			return nil, nil
		}
		return value, nil
	}
	tok, rest := tokens[0], tokens[1:]
	switch n := node.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, v := range n {
			out[k] = v
		}
		if len(rest) == 0 {
			if op == "remove" {
				delete(out, tok)
			} else {
				out[tok] = value
			}
			return out, nil
		}
		child, ok := out[tok]
		if !ok {
			return nil, fmt.Errorf("no member %q", tok)
		}
		v, err := pointerOp(child, rest, op, value)
		if err != nil {
			return nil, err
		}
		out[tok] = v
		return out, nil
	case []any:
		out := append([]any(nil), n...)
		idx := len(out)
		if tok != "-" {
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i > len(out) {
				return nil, fmt.Errorf("bad array index %q", tok)
			}
			idx = i
		}
		if len(rest) == 0 {
			switch op {
			case "add":
				out = append(out[:idx], append([]any{value}, out[idx:]...)...)
			case "replace":
				if idx >= len(out) {
					return nil, fmt.Errorf("no element %d", idx)
				}
				out[idx] = value
			case "remove":
				if idx >= len(out) {
					return nil, fmt.Errorf("no element %d", idx)
				}
				out = append(out[:idx], out[idx+1:]...)
			}
			return out, nil
		}
		if idx >= len(out) {
			return nil, fmt.Errorf("no element %d", idx)
		}
		v, err := pointerOp(out[idx], rest, op, value)
		if err != nil {
			return nil, err
		}
		out[idx] = v
		return out, nil
	case nil:
		if tok == "-" || tok == "0" {
			return pointerOp([]any{}, tokens, op, value)
		}
		return pointerOp(map[string]any{}, tokens, op, value)
	}
	return nil, fmt.Errorf("cannot descend into %q", tok)
}
