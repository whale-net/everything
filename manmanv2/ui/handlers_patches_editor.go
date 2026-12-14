package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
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

// getPatchesEditor renders the saved scope: the whole page, or only the
// form for an htmx request (Discard).
func (app *App) getPatchesEditor(w http.ResponseWriter, r *http.Request, scope patchEditorScope) {
	ctx := r.Context()
	data, saved, err := app.loadPatchesEditor(ctx, &scope)
	if err != nil {
		writePatchesEditorLoadError(w, r, scope, err)
		return
	}
	if saved != nil {
		data.Patches = patchRowsFromProto(saved.GetPatches())
		data.Frame.Version = saved.GetVersion()
	}
	app.renderPatchesEditor(w, r, data)
}

// postPatchesEditor adds a draft row or saves the draft as one scope. Every
// outcome but a successful save re-renders the posted draft unchanged.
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
	data, _, loadErr := app.loadPatchesEditor(ctx, &scope)
	if loadErr != nil {
		// The save does not need the editor chrome; render what loaded.
		log.Printf("WARNING: patch editor: load before save (strategy %d, %s %d): %v", scope.StrategyID, scope.apiLevel(), scope.entityID(), loadErr)
		data.Frame = patchesEditorFrame(scope)
		data.StrategyID = scope.StrategyID
	}
	draftVersion, saveVersion, verErr := postedEditorVersions(r.PostForm)
	data.Patches = rows
	data.Frame.Version = draftVersion
	data.Frame.State = components.EditorDirty

	if parseErr != nil || verErr != nil {
		log.Printf("WARNING: patch editor: unreadable draft (strategy %d): form=%v version=%v", scope.StrategyID, parseErr, verErr)
		data.Frame = editorFailedFrame(data.Frame, lostVersionMessage)
		app.renderPatchesEditor(w, r, data)
		return
	}
	if errors.Is(loadErr, errPatchesEditorNotFound) {
		data.Frame = editorFailedFrame(data.Frame, "this file or its owner no longer exists. Copy your edits before leaving.")
		app.renderPatchesEditor(w, r, data)
		return
	}
	if scope.StrategyID == 0 {
		data.Frame = editorFailedFrame(data.Frame, saveUnreachableMessage)
		app.renderPatchesEditor(w, r, data)
		return
	}

	if r.PostForm.Get("op") == "add" {
		data.Patches = append(data.Patches, pages.PatchEditorRow{
			Format:   data.FileFormat,
			Order:    nextPatchOrder(rows),
			VolumeID: scopeVolumeID(rows),
		})
		app.renderPatchesEditor(w, r, data)
		return
	}

	if errs := patchParseErrors(rows, data.FileFormat); len(errs) > 0 {
		data.Frame.State = components.EditorInvalid
		data.Frame.Errors = errs
		app.renderPatchesEditor(w, r, data)
		return
	}

	resp, saveErr := app.grpc.SaveConfigurationPatchScope(ctx, &manmanpb.SaveConfigurationPatchScopeRequest{
		StrategyId:      scope.StrategyID,
		Level:           scope.apiLevel(),
		EntityId:        scope.entityID(),
		ExpectedVersion: saveVersion,
		Patches:         patchRowsToProto(rows),
	})
	res := mapEditorSaveResult(data.Frame, r.PostForm, saveErr, renderPatchScopeText)
	data.Frame = res.Frame
	if saveErr == nil {
		saved := resp.GetScope()
		data.Patches = patchRowsFromProto(saved.GetPatches())
		data.Frame.Version = saved.GetVersion()
		data.Frame.Warnings = resp.GetWarnings()
	} else {
		data.Frame.Errors = remapPatchFieldErrors(data.Frame.Errors, rows)
		log.Printf("Warning: save patch scope (strategy %d, %s %d): %v", scope.StrategyID, scope.apiLevel(), scope.entityID(), saveErr)
	}
	app.renderPatchesEditor(w, r, data)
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
				if field == "" {
					field = "content"
				}
				e.Field = pages.PatchFieldName(draftIdx[k], field)
			}
		}
		out = append(out, e)
	}
	return out
}

// renderPatchesEditor writes the form alone for htmx requests, else the page.
func (app *App) renderPatchesEditor(w http.ResponseWriter, r *http.Request, data pages.PatchesEditorData) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := pages.PatchesEditorForm(data).Render(r.Context(), w); err != nil {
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
// volumes, and the saved scope. A zero StrategyID resolves to the first
// file. The returned scope is nil when the game has no config files.
func (app *App) loadPatchesEditor(ctx context.Context, scope *patchEditorScope) (pages.PatchesEditorData, *manmanpb.ConfigurationPatchScope, error) {
	data := pages.PatchesEditorData{
		Level: scope.Level,
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{User: htmxauth.GetUser(ctx)},
			Active: components.SectionGames,
		},
	}

	var cfg *manmanpb.GameConfig
	var sgcPathItem *components.LevelPathItem
	if scope.Level == pages.PatchesEditorLevelDeployment {
		sgc, err := app.fetchSGC(ctx, scope.SGCID)
		if err != nil || sgc == nil {
			return data, nil, fmt.Errorf("%w: deployment %d", errPatchesEditorNotFound, scope.SGCID)
		}
		cfg, err = app.fetchGameConfig(ctx, sgc.GetGameConfigId())
		if err != nil || cfg == nil {
			return data, nil, fmt.Errorf("%w: config %d", errPatchesEditorNotFound, sgc.GetGameConfigId())
		}
		scope.ConfigID = cfg.GetConfigId()
		scope.GameID = cfg.GetGameId()
		serverName := fmt.Sprintf("server %d", sgc.GetServerId())
		if resp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: sgc.GetServerId()}); err == nil && resp.GetServer() != nil {
			serverName = resp.GetServer().GetName()
		} else if err != nil {
			log.Printf("Warning: patch editor: get server %d: %v", sgc.GetServerId(), err)
		}
		data.OwnerName = fmt.Sprintf("%s on %s", cfg.GetName(), serverName)
		sgcPathItem = &components.LevelPathItem{Level: components.LevelDeployment, Name: serverName, URL: components.DeploymentPageURL(scope.SGCID)}
	} else {
		var err error
		cfg, err = app.fetchGameConfig(ctx, scope.ConfigID)
		if err != nil || cfg == nil || cfg.GetGameId() != scope.GameID {
			return data, nil, fmt.Errorf("%w: config %d", errPatchesEditorNotFound, scope.ConfigID)
		}
		data.OwnerName = cfg.GetName()
	}

	gameName := fmt.Sprintf("Game %d", scope.GameID)
	if game, err := app.grpc.GetGame(ctx, scope.GameID); err == nil && game != nil {
		gameName = game.GetName()
	} else if err != nil {
		log.Printf("Warning: patch editor: get game %d: %v", scope.GameID, err)
	}
	data.Path = []components.LevelPathItem{
		{Level: components.LevelGame, Name: gameName, URL: components.GamePageURL(scope.GameID)},
		{Level: components.LevelConfig, Name: cfg.GetName(), URL: components.ConfigPageURL(scope.GameID, scope.ConfigID)},
	}
	if sgcPathItem != nil {
		data.Path = append(data.Path, *sgcPathItem)
	}

	resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: scope.GameID})
	if err != nil {
		return data, nil, fmt.Errorf("list configuration strategies: %w", err)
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
			StrategyID: f.StrategyID,
			Name:       f.Name,
			TargetPath: f.TargetPath,
			Format:     f.Format,
			URL:        scope.editorURL(f.StrategyID),
			Active:     isActive,
		})
	}
	if active == nil {
		if scope.StrategyID == 0 {
			return data, nil, fmt.Errorf("%w: game %d has no config files", errPatchesEditorNotFound, scope.GameID)
		}
		return data, nil, fmt.Errorf("%w: file %d", errPatchesEditorNotFound, scope.StrategyID)
	}
	data.StrategyID = active.StrategyID
	data.FileName = active.Name
	data.TargetPath = active.TargetPath
	data.FileFormat = patchParseFormat(active.Format)
	data.Workspace.Layout.Title = active.Name + " - " + data.OwnerName

	vols, err := app.grpc.ListGameConfigVolumes(ctx, scope.ConfigID)
	if err != nil {
		log.Printf("Warning: patch editor: list volumes of config %d: %v", scope.ConfigID, err)
	}
	for _, v := range vols {
		data.Volumes = append(data.Volumes, pages.PatchEditorVolume{
			VolumeID: v.GetVolumeId(),
			Name:     fmt.Sprintf("%s (%s)", v.GetName(), v.GetContainerPath()),
		})
	}

	saved, err := app.grpc.GetConfigurationPatchScope(ctx, scope.StrategyID, scope.apiLevel(), scope.entityID())
	if err != nil {
		return data, nil, fmt.Errorf("get patch scope: %w", err)
	}

	data.Frame = patchesEditorFrame(*scope)
	data.Frame.Version = saved.GetVersion()
	return data, saved, nil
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

// parsePatchDraft reads the posted patch list, preserving content bytes.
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
// in application order.
func patchRowsFromProto(patches []*manmanpb.ScopedConfigurationPatch) []pages.PatchEditorRow {
	rows := make([]pages.PatchEditorRow, 0, len(patches))
	for _, p := range patches {
		rows = append(rows, pages.PatchEditorRow{
			PatchID:      p.GetPatchId(),
			Content:      p.GetPatchContent(),
			Format:       p.GetPatchFormat(),
			Order:        p.GetPatchOrder(),
			Disabled:     p.GetDisabled(),
			Label:        p.GetLabel(),
			VolumeID:     p.GetVolumeId(),
			PathOverride: p.GetPathOverride(),
			CRLF:         strings.Contains(p.GetPatchContent(), "\r\n"),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	return rows
}

// patchRowsToProto converts a draft into the scope save's patch list,
// leaving out rows marked for deletion.
func patchRowsToProto(rows []pages.PatchEditorRow) []*manmanpb.ScopedConfigurationPatch {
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
			VolumeId:     p.VolumeID,
			PathOverride: p.PathOverride,
		})
	}
	return out
}

// patchParseErrors rejects enabled JSON or YAML patches that do not parse,
// before anything is sent to the API.
func patchParseErrors(rows []pages.PatchEditorRow, format string) []components.FieldError {
	var errs []components.FieldError
	for i, p := range rows {
		if p.Removed || p.Disabled || strings.TrimSpace(p.Content) == "" {
			continue
		}
		f := format
		if p.Format != "" {
			f = patchParseFormat(p.Format)
		}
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
	rows := patchRowsFromProto(scope.GetPatches())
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
