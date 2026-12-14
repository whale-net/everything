package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// handleConfigVolumesEditor serves the config volumes editor:
//
//	GET  /games/{gid}/configs/{cid}/volumes  load the volume scope
//	POST /games/{gid}/configs/{cid}/volumes  save the whole scope with version
func (app *App) handleConfigVolumesEditor(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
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
	switch r.Method {
	case http.MethodGet:
		app.renderConfigVolumesEditor(w, r, gameID, configID)
	case http.MethodPost:
		app.saveConfigVolumesEditor(w, r, gameID, configID)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// redirectToConfigVolumesEditor sends a retired per-volume route to the editor.
func (app *App) redirectToConfigVolumesEditor(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	gameID, gErr := strconv.ParseInt(gameIDStr, 10, 64)
	configID, cErr := strconv.ParseInt(configIDStr, 10, 64)
	if gErr != nil || cErr != nil {
		http.Error(w, "Invalid game or config ID", http.StatusBadRequest)
		return
	}
	target := components.ConfigVolumesEditorURL(gameID, configID)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// renderConfigVolumesEditor loads the saved scope and renders it clean.
func (app *App) renderConfigVolumesEditor(w http.ResponseWriter, r *http.Request, gameID, configID int64) {
	ctx := r.Context()
	scope, err := app.grpc.GetGameConfigVolumeScope(ctx, configID)
	if err != nil {
		log.Printf("Error loading volume scope for config %d: %v", configID, err)
		writeEditorLoadError(w, r, "Could not load the saved volumes. Try again in a moment.")
		return
	}
	data := pages.ConfigVolumesEditorData{
		Frame:   volumesEditorFrame(gameID, configID, scope.GetVersion()),
		Volumes: volumeRowsFromScope(scope),
	}
	// ?volume=<id> deep-links to one volume.
	if id, err := strconv.ParseInt(r.URL.Query().Get("volume"), 10, 64); err == nil && id > 0 {
		data.Selected = pages.VolumeKeyForID(id)
	}
	app.writeConfigVolumesEditor(w, r, gameID, configID, data)
}

// saveConfigVolumesEditor parses the posted draft, saves it as one scope,
// and re-renders the form keeping the draft on any failure.
func (app *App) saveConfigVolumesEditor(w http.ResponseWriter, r *http.Request, gameID, configID int64) {
	parseErr := r.ParseForm()
	rows := parseVolumesDraft(r.PostForm)
	data := pages.ConfigVolumesEditorData{Volumes: rows, Selected: r.PostForm.Get(components.EditorSelectedField)}
	version, saveVersion, verErr := postedEditorVersions(r.PostForm)
	base := volumesEditorFrame(gameID, configID, version)
	if parseErr != nil || verErr != nil {
		log.Printf("WARNING: volumes editor: unreadable draft for config %d: form=%v version=%v", configID, parseErr, verErr)
		data.Frame = editorFailedFrame(base, lostVersionMessage)
		app.writeConfigVolumesEditor(w, r, gameID, configID, data)
		return
	}

	// Structural edits (add, revert, step moves) re-render the draft
	// without saving.
	if op := r.PostForm.Get(components.EditorOpField); op != "" {
		var warn string
		data.Volumes, data.Selected, warn = app.applyVolumesEditorOp(r.Context(), configID, rows, op, data.Selected)
		if warn != "" {
			base.Warnings = append(base.Warnings, warn)
		}
		base.State = components.EditorDirty
		base.Changes = max(countVolumeDraftChanges(data.Volumes), 1)
		data.Frame = base
		app.writeConfigVolumesEditor(w, r, gameID, configID, data)
		return
	}

	// Overlaps and missing acknowledgements are caught before any RPC so
	// the draft comes back unchanged with the reason.
	if errs := volumesDraftErrors(rows); len(errs) > 0 {
		base.State = components.EditorInvalid
		base.Errors = errs
		data.Frame = base
		app.writeConfigVolumesEditor(w, r, gameID, configID, data)
		return
	}

	scoped, saveIdx := scopedVolumesFromDraft(rows)
	saved, saveErr := app.grpc.SaveGameConfigVolumeScope(r.Context(), configID, saveVersion, scoped)
	res := mapEditorSaveResult(base, r.PostForm, saveErr, renderVolumeScopeText)
	if saveErr == nil {
		slog.Info("config volume scope saved", "config_id", configID, "version", saved.GetVersion(), "volumes", len(scoped))
		res.Frame.Version = saved.GetVersion()
		data.Frame = res.Frame
		data.Selected = savedVolumeSelection(rows, data.Selected, saved)
		data.Volumes = volumeRowsFromScope(saved)
		app.writeConfigVolumesEditor(w, r, gameID, configID, data)
		return
	}
	if res.Frame.State == components.EditorSaveFailed {
		log.Printf("Error saving volume scope for config %d: %v", configID, saveErr)
	}
	res.Frame.Changes = countVolumeDraftChanges(rows)
	res.Frame.Errors = remapVolumeFieldErrors(res.Frame.Errors, saveIdx)
	markAckViolations(rows, res.Frame.Errors)
	data.Frame = res.Frame
	data.Volumes = rows
	app.writeConfigVolumesEditor(w, r, gameID, configID, data)
}

// writeConfigVolumesEditor fills the page context and writes the form alone
// for htmx swaps, or the whole page otherwise.
func (app *App) writeConfigVolumesEditor(w http.ResponseWriter, r *http.Request, gameID, configID int64, data pages.ConfigVolumesEditorData) {
	ctx := r.Context()
	data.GameID = gameID
	data.ConfigID = configID
	data.Actions = app.volumeActionChoices(ctx, gameID, configID)
	data.Frame.Errors = append(data.Frame.Errors, volumeMountOverlaps(data.Volumes)...)
	data.Frame.Errors = dedupeFieldErrors(data.Frame.Errors)
	if len(data.Frame.Errors) > 0 && data.Frame.State == components.EditorClean {
		data.Frame.State = components.EditorInvalid
	}

	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Boosted") != "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := pages.ConfigVolumesEditorFragment(data).Render(ctx, w); err != nil {
			log.Printf("Error rendering volumes editor form: %v", err)
		}
		return
	}

	game, err := app.grpc.GetGame(ctx, gameID)
	if err != nil {
		log.Printf("Error fetching game %d: %v", gameID, err)
		http.Error(w, "Game not found", http.StatusNotFound)
		return
	}
	cfg, err := app.grpc.GetGameConfig(ctx, configID)
	if err != nil {
		log.Printf("Error fetching config %d: %v", configID, err)
		http.Error(w, "Config not found", http.StatusNotFound)
		return
	}
	title := cfg.GetName() + " volumes - " + game.GetName()
	layoutData, err := app.buildTemplLayoutData(r, title, "Games", htmxauth.GetUser(ctx), nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}
	data.Layout = layoutData
	data.Game = game
	data.Config = cfg
	if err := RenderTempl(w, r, title, pages.ConfigVolumesEditorPage(data)); err != nil {
		log.Printf("Error rendering volumes editor page: %v", err)
	}
}

// volumeActionChoices is the config's effective action list (own actions,
// inherited game actions minus hidden ones, overrides in place), in order.
func (app *App) volumeActionChoices(ctx context.Context, gameID, configID int64) []pages.VolumeActionChoice {
	scope, err := app.grpc.GetActionScope(ctx, "game_config", configID)
	if err != nil {
		log.Printf("WARNING: volumes editor: failed to load action scope for config %d; pre-backup choices omitted: %v", configID, err)
		return nil
	}
	return effectiveVolumeActionChoices(scope)
}

// effectiveVolumeActionChoices flattens an action scope to pre-backup choices.
func effectiveVolumeActionChoices(scope *manmanpb.ActionScope) []pages.VolumeActionChoice {
	type ordered struct {
		order  int32
		choice pages.VolumeActionChoice
	}
	var list []ordered
	for _, inh := range scope.GetInherited() {
		if inh.GetHidden() {
			continue
		}
		a, src := inh.GetGameAction(), components.SourceGameDefault
		if inh.GetOverrideAction() != nil {
			a, src = inh.GetOverrideAction(), components.SourceConfig
		}
		if a == nil || a.GetActionId() == 0 {
			continue
		}
		list = append(list, ordered{inh.GetDisplayOrder(), pages.VolumeActionChoice{ActionID: a.GetActionId(), Name: actionDisplayName(a), Command: a.GetCommandTemplate(), Source: src}})
	}
	for _, a := range scope.GetOwnActions() {
		if a.GetActionId() == 0 {
			continue
		}
		list = append(list, ordered{a.GetDisplayOrder(), pages.VolumeActionChoice{ActionID: a.GetActionId(), Name: actionDisplayName(a), Command: a.GetCommandTemplate(), Source: components.SourceConfig}})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].order < list[j].order })
	out := make([]pages.VolumeActionChoice, 0, len(list))
	for _, o := range list {
		out = append(out, o.choice)
	}
	return out
}

func actionDisplayName(a *manmanpb.ActionDefinition) string {
	if a.GetLabel() != "" {
		return a.GetLabel()
	}
	return a.GetName()
}

// volumesEditorFrame is the clean EditorFrame for a config's volume scope.
func volumesEditorFrame(gameID, configID, version int64) components.EditorFrameData {
	u := components.ConfigVolumesEditorURL(gameID, configID)
	return components.EditorFrameData{
		Scope:      fmt.Sprintf("config:%d:volumes", configID),
		Version:    version,
		SaveURL:    u,
		DiscardURL: u,
		State:      components.EditorClean,
	}
}

// volumeRowsFromScope maps a loaded scope to editor rows, recording each
// saved volume's identity for acknowledgement checks.
func volumeRowsFromScope(scope *manmanpb.GameConfigVolumeScope) []pages.VolumeEditorRow {
	rows := make([]pages.VolumeEditorRow, 0, len(scope.GetVolumes()))
	for _, v := range scope.GetVolumes() {
		row := pages.VolumeEditorRow{
			VolumeID:      v.GetVolumeId(),
			Name:          v.GetName(),
			Description:   v.GetDescription(),
			VolumeType:    normalizeVolumeType(v.GetVolumeType()),
			ContainerPath: v.GetContainerPath(),
			HostSubpath:   v.GetHostSubpath(),
			ReadOnly:      v.GetReadOnly(),
			SavedName:     v.GetName(),
			SavedType:     normalizeVolumeType(v.GetVolumeType()),
		}
		if b := v.GetBackup(); b != nil {
			row.HasBackup = true
			row.BackupConfigID = b.GetBackupConfigId()
			row.CadenceMinutes = b.GetCadenceMinutes()
			row.BackupPath = b.GetBackupPath()
			row.BackupEnabled = b.GetEnabled()
			row.PreBackupActionIDs = append([]int64(nil), b.GetPreBackupActionIds()...)
		}
		rows = append(rows, withDefaultBackup(row))
	}
	return rows
}

func normalizeVolumeType(t string) string {
	if t == "" {
		return "bind"
	}
	return t
}

var volumeFieldKey = regexp.MustCompile(`^volumes\[(\d+)\]\.`)

// parseVolumesDraft reads the posted volume rows, in form order. Blank new
// rows are kept so row indices match the rendered form; saving skips them.
func parseVolumesDraft(form url.Values) []pages.VolumeEditorRow {
	seen := map[int]bool{}
	var idx []int
	for k := range form {
		m := volumeFieldKey.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		i, err := strconv.Atoi(m[1])
		if err != nil || seen[i] {
			continue
		}
		seen[i] = true
		idx = append(idx, i)
	}
	sort.Ints(idx)

	rows := make([]pages.VolumeEditorRow, 0, len(idx))
	for _, i := range idx {
		get := func(f string) string { return form.Get(fmt.Sprintf("volumes[%d].%s", i, f)) }
		on := func(f string) bool { v := get(f); return v == "on" || v == "true" || v == "1" }
		row := pages.VolumeEditorRow{
			Name:             strings.TrimSpace(get("name")),
			Description:      get("description"),
			VolumeType:       normalizeVolumeType(get("volume_type")),
			ContainerPath:    strings.TrimSpace(get("container_path")),
			HostSubpath:      strings.TrimSpace(get("host_subpath")),
			ReadOnly:         on("read_only"),
			SavedName:        get("saved_name"),
			SavedType:        get("saved_type"),
			Removed:          on("remove"),
			HasBackup:        on("has_backup"),
			BackupPath:       strings.TrimSpace(get("backup_path")),
			BackupEnabled:    on("backup_enabled"),
			IdentityAck:      get("identity_ack") == "start_empty",
			ReattachAck:      on("reattach_ack"),
			NeedsReattachAck: on("needs_reattach_ack"),
		}
		row.VolumeID, _ = strconv.ParseInt(get("volume_id"), 10, 64)
		row.BackupConfigID, _ = strconv.ParseInt(get("backup_config_id"), 10, 64)
		if c, err := strconv.ParseInt(get("cadence_minutes"), 10, 32); err == nil {
			row.CadenceMinutes = int32(c)
		}
		for _, s := range form[fmt.Sprintf("volumes[%d].pre_backup_action_ids", i)] {
			id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			if err == nil && id > 0 {
				row.PreBackupActionIDs = append(row.PreBackupActionIDs, id)
			}
		}
		if row.SavedType != "" {
			row.SavedType = normalizeVolumeType(row.SavedType)
		}
		row.NeedsIdentityAck = volumeIdentityChanged(row)
		rows = append(rows, row)
	}
	return rows
}

// volumeIdentityChanged reports a saved volume renamed or switched type.
func volumeIdentityChanged(row pages.VolumeEditorRow) bool {
	if row.VolumeID == 0 || row.Removed {
		return false
	}
	return row.Name != row.SavedName || row.VolumeType != row.SavedType
}

// isBlankNewVolume is the untouched "Add volume" row.
func isBlankNewVolume(row pages.VolumeEditorRow) bool {
	return row.VolumeID == 0 && row.Name == "" && row.ContainerPath == "" && row.HostSubpath == "" && row.Description == ""
}

// defaultBackupCadenceMinutes pre-fills the schedule of a volume without one.
const defaultBackupCadenceMinutes = 60

// withDefaultBackup fills a row without a backup with the schedule offered
// when the user turns backups on.
func withDefaultBackup(row pages.VolumeEditorRow) pages.VolumeEditorRow {
	if row.HasBackup {
		return row
	}
	row.CadenceMinutes = defaultBackupCadenceMinutes
	row.BackupPath = "."
	row.BackupEnabled = true
	return row
}

// scopedVolumesFromDraft builds the Save request's full volume list,
// carrying identity and reattach acknowledgements. saveIdx maps each
// request index back to its draft row.
func scopedVolumesFromDraft(rows []pages.VolumeEditorRow) ([]*manmanpb.ScopedGameConfigVolume, []int) {
	out := make([]*manmanpb.ScopedGameConfigVolume, 0, len(rows))
	var saveIdx []int
	for i, row := range rows {
		if row.Removed || isBlankNewVolume(row) {
			continue
		}
		v := &manmanpb.ScopedGameConfigVolume{
			VolumeId:      row.VolumeID,
			Name:          row.Name,
			Description:   row.Description,
			VolumeType:    normalizeVolumeType(row.VolumeType),
			ContainerPath: row.ContainerPath,
			HostSubpath:   row.HostSubpath,
			ReadOnly:      row.ReadOnly,
			ReattachAck:   row.VolumeID == 0 && row.ReattachAck,
		}
		if row.NeedsIdentityAck && row.IdentityAck {
			v.IdentityAck = &manmanpb.VolumeIdentityAck{DataChoice: manmanpb.VolumeDataChoice_VOLUME_DATA_CHOICE_START_EMPTY}
		}
		if row.HasBackup {
			backupPath := row.BackupPath
			if backupPath == "" {
				backupPath = "."
			}
			v.Backup = &manmanpb.ScopedBackupSchedule{
				BackupConfigId:     row.BackupConfigID,
				CadenceMinutes:     row.CadenceMinutes,
				BackupPath:         backupPath,
				Enabled:            row.BackupEnabled,
				PreBackupActionIds: append([]int64(nil), row.PreBackupActionIDs...),
			}
		}
		out = append(out, v)
		saveIdx = append(saveIdx, i)
	}
	return out, saveIdx
}

// volumesDraftErrors are the checks the editor makes before saving:
// overlapping mounts and missing identity acknowledgements.
func volumesDraftErrors(rows []pages.VolumeEditorRow) []components.FieldError {
	errs := volumeMountOverlaps(rows)
	for i, row := range rows {
		if isBlankNewVolume(row) {
			continue
		}
		if row.HasBackup && !row.Removed && row.CadenceMinutes < 1 {
			errs = append(errs, components.FieldError{
				Field:   fmt.Sprintf("volumes[%d].cadence_minutes", i),
				Message: fmt.Sprintf("backup cadence for %q must be at least 1 minute", row.Name),
			})
		}
		if row.NeedsIdentityAck && !row.IdentityAck {
			errs = append(errs, components.FieldError{
				Field:   fmt.Sprintf("volumes[%d].identity_ack", i),
				Message: fmt.Sprintf("renaming or changing the type of %q gives each deployment a new, empty location; the old data stays on the host and is not cleaned up. Choose \"Start empty\" to save.", row.SavedName),
			})
		}
		if row.VolumeID == 0 && row.NeedsReattachAck && !row.ReattachAck {
			errs = append(errs, components.FieldError{
				Field:   fmt.Sprintf("volumes[%d].reattach_ack", i),
				Message: fmt.Sprintf("a deleted volume named %q exists; saving reattaches its existing data. Acknowledge to save.", row.Name),
			})
		}
	}
	return errs
}

// volumeMountOverlaps returns a field error for every pair of volumes whose
// container paths are equal or nested.
func volumeMountOverlaps(rows []pages.VolumeEditorRow) []components.FieldError {
	var errs []components.FieldError
	paths := make([]string, len(rows))
	for i, row := range rows {
		if row.Removed || !strings.HasPrefix(row.ContainerPath, "/") {
			continue
		}
		paths[i] = path.Clean(row.ContainerPath)
	}
	for i := range paths {
		for j := 0; j < i; j++ {
			if paths[i] == "" || paths[j] == "" || !containerPathsOverlap(paths[i], paths[j]) {
				continue
			}
			errs = append(errs, components.FieldError{
				Field:   fmt.Sprintf("volumes[%d].container_path", i),
				Message: volumeOverlapMessage(paths[i], rows[j].Name, paths[j]),
			})
		}
	}
	return errs
}

// volumeOverlapMessage explains why path p cannot share the other volume's
// mount point; mounts may not nest.
func volumeOverlapMessage(p, otherName, other string) string {
	switch {
	case other != "/" && strings.HasPrefix(p, other+"/") || p != other && other == "/":
		return fmt.Sprintf("Inside the %s volume (%s). Mounts can't nest, so files here would hide part of %s; move it outside %s to save.", otherName, other, otherName, other)
	case p != "/" && strings.HasPrefix(other, p+"/") || p != other && p == "/":
		return fmt.Sprintf("Contains the %s volume (%s). Mounts can't nest; move one of them to save.", otherName, other)
	}
	return fmt.Sprintf("container path %s overlaps volume %q at %s", p, otherName, other)
}

// containerPathsOverlap reports whether two cleaned absolute paths are
// equal or one contains the other.
func containerPathsOverlap(a, b string) bool {
	if a == b || a == "/" || b == "/" {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// remapVolumeFieldErrors rewrites server field paths from request indices
// to draft row indices.
func remapVolumeFieldErrors(errs []components.FieldError, saveIdx []int) []components.FieldError {
	out := make([]components.FieldError, 0, len(errs))
	for _, e := range errs {
		if m := volumeFieldKey.FindStringSubmatch(e.Field); m != nil {
			if k, err := strconv.Atoi(m[1]); err == nil && k < len(saveIdx) {
				e.Field = fmt.Sprintf("volumes[%d].", saveIdx[k]) + e.Field[len(m[0]):]
			}
		}
		out = append(out, e)
	}
	return out
}

// markAckViolations flags rows whose save was rejected for a missing
// acknowledgement so the form shows the prompt.
func markAckViolations(rows []pages.VolumeEditorRow, errs []components.FieldError) {
	for _, e := range errs {
		m := volumeFieldKey.FindStringSubmatch(e.Field)
		if m == nil {
			continue
		}
		i, err := strconv.Atoi(m[1])
		if err != nil || i >= len(rows) {
			continue
		}
		switch e.Field[len(m[0]):] {
		case "reattach_ack":
			rows[i].NeedsReattachAck = true
		case "identity_ack":
			rows[i].NeedsIdentityAck = true
		}
	}
}

// countVolumeDraftChanges approximates the unsaved change count: new,
// removed and identity-changed volumes.
func countVolumeDraftChanges(rows []pages.VolumeEditorRow) int {
	n := 0
	for _, row := range rows {
		if row.VolumeID == 0 || row.Removed || row.NeedsIdentityAck {
			n++
		}
	}
	return n
}

func dedupeFieldErrors(errs []components.FieldError) []components.FieldError {
	seen := map[components.FieldError]bool{}
	out := errs[:0:0]
	for _, e := range errs {
		if seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	return out
}

// renderVolumeScopeText shows a conflicting saved scope read-only.
func renderVolumeScopeText(current any) string {
	scope, ok := current.(*manmanpb.GameConfigVolumeScope)
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, v := range scope.GetVolumes() {
		fmt.Fprintf(&b, "%s  %s  %s", v.GetName(), normalizeVolumeType(v.GetVolumeType()), v.GetContainerPath())
		if v.GetReadOnly() {
			b.WriteString("  read-only")
		}
		if bk := v.GetBackup(); bk != nil {
			fmt.Fprintf(&b, "  backup every %dm", bk.GetCadenceMinutes())
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return "No volumes."
	}
	return b.String()
}

// applyVolumesEditorOp applies one structural edit to the draft and returns
// it with the item key to select and a warning when the edit could not run.
func (app *App) applyVolumesEditorOp(ctx context.Context, configID int64, rows []pages.VolumeEditorRow, op, selected string) ([]pages.VolumeEditorRow, string, string) {
	if rest, ok := strings.CutPrefix(op, "revert:"); ok {
		i, err := strconv.Atoi(rest)
		if err != nil || i < 0 || i >= len(rows) {
			return rows, selected, ""
		}
		if rows[i].VolumeID == 0 {
			rows = append(rows[:i:i], rows[i+1:]...)
			return rows, "", ""
		}
		scope, err := app.grpc.GetGameConfigVolumeScope(ctx, configID)
		if err != nil {
			log.Printf("WARNING: volumes editor: revert could not load the saved scope for config %d: %v", configID, err)
			return rows, selected, "Could not load the saved volume to revert. Your draft is unchanged; try again."
		}
		for _, saved := range volumeRowsFromScope(scope) {
			if saved.VolumeID == rows[i].VolumeID {
				rows[i] = saved
				return rows, pages.VolumeItemKey(i, saved), ""
			}
		}
		return rows, selected, "This volume is no longer saved on the config; delete it or save it as is."
	}
	lop, ok := components.ParseListOp(op)
	if !ok {
		return rows, selected, ""
	}
	if lop.List == pages.VolumesListName && lop.Kind == components.ListOpAdd {
		row := withDefaultBackup(pages.VolumeEditorRow{VolumeType: "bind"})
		rows = append(rows, row)
		return rows, pages.VolumeItemKey(len(rows)-1, row), ""
	}
	for i := range rows {
		if lop.List != pages.VolumeStepsListName(i) {
			continue
		}
		// Add needs no change: the step picker's choice was parsed in.
		if lop.Kind != components.ListOpAdd {
			rows[i].PreBackupActionIDs, _ = components.ApplyListOp(rows[i].PreBackupActionIDs, lop, nil)
		}
		return rows, pages.VolumeItemKey(i, rows[i]), ""
	}
	return rows, selected, ""
}

// savedVolumeSelection keeps a just-saved new volume selected: its draft key
// is positional until the save assigns it an id, matched here by name.
func savedVolumeSelection(rows []pages.VolumeEditorRow, selected string, saved *manmanpb.GameConfigVolumeScope) string {
	for i, row := range rows {
		if row.VolumeID != 0 || pages.VolumeItemKey(i, row) != selected {
			continue
		}
		for _, v := range saved.GetVolumes() {
			if v.GetName() == row.Name {
				return pages.VolumeKeyForID(v.GetVolumeId())
			}
		}
	}
	return selected
}
