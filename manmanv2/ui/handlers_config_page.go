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
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// configPageDeployment is one deployment of the config with its host and
// deployment-level env patch values.
type configPageDeployment struct {
	SGC        *manmanpb.ServerGameConfig
	ServerName string
	EnvPatch   map[string]string
	Status     string
}

// configPageState is everything the Config page reads, plus what the
// settings draft is diffed against.
type configPageState struct {
	game        *manmanpb.Game
	cfg         *manmanpb.GameConfig
	gameDefault map[string]string
	deps        []configPageDeployment
	data        pages.ConfigPageData
}

// renderConfigPage renders the Config page for /games/{gid}/configs/{cid}.
func (app *App) renderConfigPage(w http.ResponseWriter, r *http.Request, gameID, configID int64) {
	st, code, err := app.loadConfigPage(r, gameID, configID)
	if err != nil {
		log.Printf("Error loading config page %d: %v", configID, err)
		http.Error(w, err.Error(), code)
		return
	}
	data := st.data
	data.Settings = st.settingsView(st.savedDraft())
	data.DeployError = strings.TrimSpace(r.URL.Query().Get("deploy_error"))
	title := st.cfg.GetName() + " - " + st.game.GetName()
	RenderTempl(w, r, title, pages.ConfigPage(data))
}

// loadConfigPage reads the game, config and every summary the page shows.
// Summary reads that fail are logged and left empty.
func (app *App) loadConfigPage(r *http.Request, gameID, configID int64) (*configPageState, int, error) {
	ctx := r.Context()
	user := htmxauth.GetUser(ctx)

	game, err := app.grpc.GetGame(ctx, gameID)
	if err != nil {
		return nil, http.StatusNotFound, fmt.Errorf("Game not found")
	}
	cfg, err := app.grpc.GetGameConfig(ctx, configID)
	if err != nil || cfg.GetGameId() != 0 && cfg.GetGameId() != gameID {
		return nil, http.StatusNotFound, fmt.Errorf("Config not found")
	}

	var strategies []*manmanpb.ConfigurationStrategy
	if resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID}); err != nil {
		log.Printf("WARNING: config page %d: list configuration strategies: %v", configID, err)
	} else {
		strategies = resp.GetStrategies()
	}
	envStrategy := findEnvStrategy(strategies)
	var gameDefault map[string]string
	if envStrategy != nil {
		gameDefault = parsePropertiesContent(envStrategy.GetBaseTemplate())
	}

	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("WARNING: config page %d: list servers: %v", configID, err)
	}
	sort.SliceStable(servers, func(i, j int) bool { return servers[i].GetName() < servers[j].GetName() })

	deps, err := app.configPageDeployments(ctx, configID, envStrategy, servers)
	if err != nil {
		log.Printf("WARNING: config page %d: load deployments: %v", configID, err)
	}

	layoutData, err := app.buildTemplLayoutData(r, cfg.GetName()+" - "+game.GetName(), "Games", user, nil)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("Failed to build layout")
	}

	volumeScope, err := app.grpc.GetGameConfigVolumeScope(ctx, configID)
	if err != nil {
		log.Printf("WARNING: config page %d: volume scope: %v", configID, err)
	}
	files := configFileEntries(strategies)
	patchTargets := app.loadConfigFilePatches(ctx, configID, files)
	attachments, err := app.grpc.GetGameConfigLibraryAttachments(ctx, configID)
	if err != nil {
		log.Printf("WARNING: config page %d: library attachments: %v", configID, err)
	}
	mods := app.configPageMods(ctx, configID)
	actionScope, err := app.grpc.GetActionScope(ctx, manman.ActionLevelGameConfig, configID)
	if err != nil {
		log.Printf("WARNING: config page %d: action scope: %v", configID, err)
	}

	st := &configPageState{game: game, cfg: cfg, gameDefault: gameDefault, deps: deps}
	st.data = pages.ConfigPageData{
		Layout:      layoutData,
		Game:        game,
		Config:      cfg,
		IsAdmin:     components.HasAdminRole(user),
		Ports:       buildConfigPorts(deps),
		Deployments: buildConfigDeploymentRows(deps),
		Files:       files,
		Volumes:     buildConfigVolumes(volumeScope, patchTargets, attachments, mods),
		Mods:        mods,
		Actions:     buildConfigActions(actionScope, volumeScope),
		Servers:     servers,
	}
	return st, http.StatusOK, nil
}

func findEnvStrategy(strategies []*manmanpb.ConfigurationStrategy) *manmanpb.ConfigurationStrategy {
	for _, s := range strategies {
		if s.GetStrategyType() == manman.StrategyTypeEnvVars {
			return s
		}
	}
	return nil
}

// configPageDeployments loads the config's deployments with their host
// names, latest session status and deployment-level env patches, sorted by
// host name.
func (app *App) configPageDeployments(ctx context.Context, configID int64, envStrategy *manmanpb.ConfigurationStrategy, servers []*manmanpb.Server) ([]configPageDeployment, error) {
	all, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to list deployments: %w", err)
	}
	serverNames := make(map[int64]string, len(servers))
	for _, s := range servers {
		serverNames[s.GetServerId()] = s.GetName()
	}

	var deps []configPageDeployment
	for _, sgc := range all {
		if sgc.GetGameConfigId() != configID {
			continue
		}
		d := configPageDeployment{SGC: sgc, ServerName: serverNames[sgc.GetServerId()]}
		if d.ServerName == "" {
			d.ServerName = fmt.Sprintf("server %d", sgc.GetServerId())
		}
		sessions, err := app.grpc.ListSessionsWithFilters(ctx, &manmanpb.ListSessionsRequest{ServerGameConfigId: sgc.GetServerGameConfigId(), PageSize: 20})
		if err != nil {
			log.Printf("WARNING: config page: sessions for deployment %d: %v", sgc.GetServerGameConfigId(), err)
		}
		mine := sessions[:0:0]
		for _, s := range sessions {
			if s.GetServerGameConfigId() == sgc.GetServerGameConfigId() {
				mine = append(mine, s)
			}
		}
		d.Status = pages.TreeDeploymentStatus(components.LatestSession(mine))
		if envStrategy != nil {
			patch, err := app.sgcEnvPatchForStrategy(ctx, envStrategy.GetStrategyId(), sgc.GetServerGameConfigId())
			if err != nil {
				log.Printf("WARNING: config page: env overrides for deployment %d: %v", sgc.GetServerGameConfigId(), err)
			} else {
				d.EnvPatch = patch
			}
		}
		deps = append(deps, d)
	}
	sort.SliceStable(deps, func(i, j int) bool {
		if deps[i].ServerName != deps[j].ServerName {
			return deps[i].ServerName < deps[j].ServerName
		}
		return deps[i].SGC.GetServerGameConfigId() < deps[j].SGC.GetServerGameConfigId()
	})
	return deps, nil
}

// sgcEnvPatchForStrategy merges every deployment-level env patch of one
// deployment into a single KEY=VALUE map, later patches winning.
func (app *App) sgcEnvPatchForStrategy(ctx context.Context, strategyID, sgcID int64) (map[string]string, error) {
	level := manman.PatchLevelServerGameConfig
	resp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{
		StrategyId: &strategyID,
		PatchLevel: &level,
		EntityId:   &sgcID,
	})
	if err != nil {
		return nil, err
	}
	patches := resp.GetPatches()
	sort.SliceStable(patches, func(i, j int) bool { return patches[i].GetPatchOrder() < patches[j].GetPatchOrder() })
	out := map[string]string{}
	for _, p := range patches {
		for k, v := range parsePropertiesContent(p.GetPatchContent()) {
			out[k] = v
		}
	}
	return out, nil
}

// loadConfigFilePatches fills each file's config-level patches in place and
// returns how many patches target each volume.
func (app *App) loadConfigFilePatches(ctx context.Context, configID int64, files []pages.ConfigFileEntry) map[int64]int {
	targets := map[int64]int{}
	for i := range files {
		scope, err := app.grpc.GetConfigurationPatchScope(ctx, files[i].StrategyID, manman.PatchLevelGameConfig, configID)
		if err != nil {
			log.Printf("WARNING: config page %d: patches for file %d: %v", configID, files[i].StrategyID, err)
			continue
		}
		patches := append([]*manmanpb.ScopedConfigurationPatch(nil), scope.GetPatches()...)
		sort.SliceStable(patches, func(a, b int) bool { return patches[a].GetPatchOrder() < patches[b].GetPatchOrder() })
		for _, p := range patches {
			files[i].Patches = append(files[i].Patches, pages.ConfigFilePatch{
				Label:    p.GetLabel(),
				Content:  firstLine(p.GetPatchContent()),
				Disabled: p.GetDisabled(),
			})
			if p.GetVolumeId() != 0 {
				targets[p.GetVolumeId()]++
			}
		}
	}
	return targets
}

// firstLine is a patch's first non-blank line, marked when more follow.
func firstLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	out := strings.TrimSpace(lines[0])
	if len(lines) > 1 {
		out += " ..."
	}
	return out
}

// configPageMods lists the config's workshop libraries with addon counts.
func (app *App) configPageMods(ctx context.Context, configID int64) []pages.ConfigModSummary {
	libs, err := app.grpc.ListGameConfigLibraries(ctx, configID)
	if err != nil {
		log.Printf("WARNING: config page %d: list libraries: %v", configID, err)
		return nil
	}
	out := make([]pages.ConfigModSummary, 0, len(libs))
	for _, l := range libs {
		m := pages.ConfigModSummary{ConfigLibraryRef: pages.ConfigLibraryRef{ID: l.GetLibraryId(), Name: l.GetName()}}
		if addons, err := app.grpc.GetLibraryAddons(ctx, l.GetLibraryId()); err != nil {
			log.Printf("WARNING: config page %d: library %d addons: %v", configID, l.GetLibraryId(), err)
		} else {
			m.AddonCount = len(addons)
		}
		out = append(out, m)
	}
	return out
}

// buildConfigPorts groups the deployments' port bindings by container port.
func buildConfigPorts(deps []configPageDeployment) []pages.ConfigPortRow {
	type key struct {
		port  int32
		proto string
	}
	rows := map[key]*pages.ConfigPortRow{}
	var order []key
	for _, d := range deps {
		for _, b := range d.SGC.GetPortBindings() {
			k := key{b.GetContainerPort(), portProtocol(b)}
			row, ok := rows[k]
			if !ok {
				row = &pages.ConfigPortRow{ContainerPort: k.port, Protocol: k.proto}
				rows[k] = row
				order = append(order, k)
			}
			row.Uses = append(row.Uses, pages.ConfigPortUse{SGCID: d.SGC.GetServerGameConfigId(), ServerName: d.ServerName, HostPort: b.GetHostPort()})
		}
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].port != order[j].port {
			return order[i].port < order[j].port
		}
		return order[i].proto < order[j].proto
	})
	out := make([]pages.ConfigPortRow, 0, len(order))
	for _, k := range order {
		out = append(out, *rows[k])
	}
	return out
}

func portProtocol(b *manmanpb.PortBinding) string {
	if b.GetProtocol() == "" {
		return "TCP"
	}
	return strings.ToUpper(b.GetProtocol())
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// buildConfigDeploymentRows lists the config's deployments with the number
// of env vars each overrides.
func buildConfigDeploymentRows(deps []configPageDeployment) []pages.ConfigDeploymentRow {
	rows := make([]pages.ConfigDeploymentRow, 0, len(deps))
	for _, d := range deps {
		rows = append(rows, pages.ConfigDeploymentRow{
			SGCID:         d.SGC.GetServerGameConfigId(),
			ServerName:    d.ServerName,
			Status:        d.Status,
			OverrideCount: len(d.EnvPatch) + len(d.SGC.GetPortBindings()),
		})
	}
	return rows
}

// configFileEntries lists the game's file strategies for the patch editor,
// in apply order.
func configFileEntries(strategies []*manmanpb.ConfigurationStrategy) []pages.ConfigFileEntry {
	sorted := append([]*manmanpb.ConfigurationStrategy(nil), strategies...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].GetApplyOrder() < sorted[j].GetApplyOrder() })
	var out []pages.ConfigFileEntry
	for _, s := range sorted {
		if !strings.HasPrefix(s.GetStrategyType(), "file_") {
			continue
		}
		out = append(out, pages.ConfigFileEntry{
			StrategyID:       s.GetStrategyId(),
			Name:             s.GetName(),
			TargetPath:       s.GetTargetPath(),
			Format:           strings.TrimPrefix(s.GetStrategyType(), "file_"),
			FromGameTemplate: strings.TrimSpace(s.GetBaseTemplate()) != "",
		})
	}
	return out
}

// buildConfigVolumes summarises the volume scope: backup cadence, nesting,
// and the patches and libraries that target each volume.
func buildConfigVolumes(scope *manmanpb.GameConfigVolumeScope, patchTargets map[int64]int, attachments []*manmanpb.GameConfigWorkshopLibrary, mods []pages.ConfigModSummary) []pages.ConfigVolumeSummary {
	modNames := map[int64]string{}
	for _, m := range mods {
		modNames[m.ID] = m.Name
	}
	libsByVolume := map[int64][]pages.ConfigLibraryRef{}
	for _, a := range attachments {
		if a.GetVolumeId() == 0 {
			continue
		}
		name := modNames[a.GetLibraryId()]
		if name == "" {
			name = fmt.Sprintf("library %d", a.GetLibraryId())
		}
		libsByVolume[a.GetVolumeId()] = append(libsByVolume[a.GetVolumeId()], pages.ConfigLibraryRef{ID: a.GetLibraryId(), Name: name})
	}
	vols := scope.GetVolumes()
	out := make([]pages.ConfigVolumeSummary, 0, len(vols))
	for _, v := range vols {
		s := pages.ConfigVolumeSummary{
			Name:          v.GetName(),
			VolumeType:    v.GetVolumeType(),
			ContainerPath: v.GetContainerPath(),
			ReadOnly:      v.GetReadOnly(),
			PatchTargets:  patchTargets[v.GetVolumeId()],
			Libraries:     libsByVolume[v.GetVolumeId()],
		}
		if b := v.GetBackup(); b != nil && b.GetEnabled() {
			s.BackupEveryMinutes = b.GetCadenceMinutes()
			s.PreBackupSteps = len(b.GetPreBackupActionIds())
		}
		for _, other := range vols {
			if other != v && pathInside(v.GetContainerPath(), other.GetContainerPath()) {
				s.InsideOf = other.GetName()
				break
			}
		}
		out = append(out, s)
	}
	return out
}

// pathInside reports whether child is strictly below parent.
func pathInside(child, parent string) bool {
	parent = strings.TrimRight(parent, "/")
	return parent != "" && child != parent && strings.HasPrefix(child, parent+"/")
}

// buildConfigActions is the config's merged action list in display order:
// inherited game actions (overridden or hidden) and the config's own.
func buildConfigActions(scope *manmanpb.ActionScope, volumes *manmanpb.GameConfigVolumeScope) []pages.ConfigActionSummary {
	preBackup := map[int64]int{}
	for _, v := range volumes.GetVolumes() {
		for i, id := range v.GetBackup().GetPreBackupActionIds() {
			if _, ok := preBackup[id]; !ok {
				preBackup[id] = i + 1
			}
		}
	}
	type entry struct {
		order int32
		s     pages.ConfigActionSummary
	}
	var entries []entry
	for _, in := range scope.GetInherited() {
		a := in.GetGameAction()
		s := pages.ConfigActionSummary{Source: components.SourceGameDefault, Hidden: in.GetHidden(), PreBackup: preBackup[a.GetActionId()]}
		if o := in.GetOverrideAction(); o != nil {
			a = o
			s.Source = components.SourceConfig
			s.OverridesGame = true
		}
		s.Label = actionLabel(a)
		s.Command = a.GetCommandTemplate()
		s.Confirms = a.GetRequiresConfirmation()
		entries = append(entries, entry{in.GetDisplayOrder(), s})
	}
	for _, a := range scope.GetOwnActions() {
		entries = append(entries, entry{a.GetDisplayOrder(), pages.ConfigActionSummary{
			Label:     actionLabel(a),
			Command:   a.GetCommandTemplate(),
			Source:    components.SourceConfig,
			Confirms:  a.GetRequiresConfirmation(),
			PreBackup: preBackup[a.GetActionId()],
		}})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].order < entries[j].order })
	out := make([]pages.ConfigActionSummary, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.s)
	}
	return out
}

func actionLabel(a *manmanpb.ActionDefinition) string {
	if a.GetLabel() != "" {
		return a.GetLabel()
	}
	return a.GetName()
}

// --- Settings editor ---------------------------------------------------------

// configEnvDraft is one posted env row.
type configEnvDraft struct {
	key, value string
	isNew      bool
}

// configSettingsDraft is the posted settings draft.
type configSettingsDraft struct {
	name, image, args, entrypoint, command string
	env                                    []configEnvDraft
}

// savedDraft is the saved config as a draft, env sorted by name.
func (st *configPageState) savedDraft() configSettingsDraft {
	return configDraftFrom(st.cfg)
}

func configDraftFrom(cfg *manmanpb.GameConfig) configSettingsDraft {
	d := configSettingsDraft{
		name:       cfg.GetName(),
		image:      cfg.GetImage(),
		args:       cfg.GetArgsTemplate(),
		entrypoint: strings.Join(cfg.GetEntrypoint(), "\n"),
		command:    strings.Join(cfg.GetCommand(), "\n"),
	}
	for _, k := range sortedKeys(cfg.GetEnvTemplate()) {
		d.env = append(d.env, configEnvDraft{key: k, value: cfg.GetEnvTemplate()[k]})
	}
	return d
}

// parseConfigSettingsDraft reads the posted settings draft.
func parseConfigSettingsDraft(form url.Values) configSettingsDraft {
	d := configSettingsDraft{
		name:       strings.TrimSpace(form.Get("name")),
		image:      strings.TrimSpace(form.Get("image")),
		args:       form.Get("args_template"),
		entrypoint: form.Get("entrypoint"),
		command:    form.Get("command"),
	}
	for _, i := range postedIndices(form, "env") {
		d.env = append(d.env, configEnvDraft{
			key:   strings.TrimSpace(form.Get(pages.ConfigEnvField(i, "key"))),
			value: form.Get(pages.ConfigEnvField(i, "value")),
			isNew: form.Get(pages.ConfigEnvField(i, "new")) == "1",
		})
	}
	return d
}

// envMap is the draft's env template; blank new rows are dropped.
func (d configSettingsDraft) envMap() map[string]string {
	out := make(map[string]string, len(d.env))
	for _, e := range d.env {
		if e.key == "" {
			continue
		}
		out[e.key] = e.value
	}
	return out
}

// argLines splits a one-argument-per-line field, dropping blank lines.
func argLines(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// applyOp applies one env row op to the draft.
func (st *configPageState) applyOp(d *configSettingsDraft, op string) error {
	name, arg, _ := strings.Cut(op, ":")
	switch name {
	case pages.ConfigOpEnvAdd:
		d.env = append(d.env, configEnvDraft{isNew: true})
	case pages.ConfigOpEnvRemove:
		i, err := strconv.Atoi(arg)
		if err != nil || i < 0 || i >= len(d.env) {
			return fmt.Errorf("remove env row %q: no such row", arg)
		}
		d.env = append(d.env[:i:i], d.env[i+1:]...)
	case pages.ConfigOpEnvSet:
		for _, e := range d.env {
			if e.key == arg {
				return nil
			}
		}
		v, ok := st.gameDefault[arg]
		if !ok {
			return fmt.Errorf("set env %q: not a game default", arg)
		}
		d.env = append(d.env, configEnvDraft{key: arg, value: v})
	default:
		return fmt.Errorf("unknown op %q", op)
	}
	return nil
}

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// configDraftErrors validates the draft: per-field messages for inline
// display and the list the editor frame shows.
type configDraftErrors struct {
	name, image string
	env         map[int]string
	list        []components.FieldError
}

func validateConfigDraft(d configSettingsDraft) configDraftErrors {
	errs := configDraftErrors{env: map[int]string{}}
	if d.name == "" {
		errs.name = "Name is required."
		errs.list = append(errs.list, components.FieldError{Field: "Name", Message: errs.name})
	}
	if d.image == "" {
		errs.image = "Image is required."
		errs.list = append(errs.list, components.FieldError{Field: "Image", Message: errs.image})
	}
	seen := map[string]bool{}
	for i, e := range d.env {
		var msg string
		switch {
		case e.key == "" && e.value == "":
			continue
		case e.key == "":
			msg = "Name the variable, or remove the row."
		case !envKeyPattern.MatchString(e.key):
			msg = "Use letters, digits and underscores, not starting with a digit."
		case seen[e.key]:
			msg = "Already set above. Remove one of the rows."
		}
		seen[e.key] = true
		if msg != "" {
			errs.env[i] = msg
			field := e.key
			if field == "" {
				field = fmt.Sprintf("Variable %d", i+1)
			}
			errs.list = append(errs.list, components.FieldError{Field: field, Message: msg})
		}
	}
	return errs
}

// changes counts the settings that differ between the saved config and d.
func (st *configPageState) changes(d configSettingsDraft) int {
	saved := st.savedDraft()
	n := 0
	for _, pair := range [][2]string{
		{saved.name, d.name},
		{saved.image, d.image},
		{saved.args, d.args},
		{strings.Join(argLines(saved.entrypoint), "\n"), strings.Join(argLines(d.entrypoint), "\n")},
		{strings.Join(argLines(saved.command), "\n"), strings.Join(argLines(d.command), "\n")},
	} {
		if pair[0] != pair[1] {
			n++
		}
	}
	before, after := saved.envMap(), d.envMap()
	for k, v := range after {
		if old, ok := before[k]; !ok || old != v {
			n++
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			n++
		}
	}
	for _, e := range d.env {
		if e.isNew && e.key == "" {
			n++
		}
	}
	return n
}

// settingsView renders draft d: draft rows in draft order, then the game
// defaults the config does not set, each with its overriding deployments.
func (st *configPageState) settingsView(d configSettingsDraft) pages.ConfigSettings {
	s := pages.ConfigSettings{
		Frame: components.EditorFrameData{
			Scope:      fmt.Sprintf("config:%d:settings", st.cfg.GetConfigId()),
			SaveURL:    pages.ConfigSettingsURL(st.game.GetGameId(), st.cfg.GetConfigId()),
			DiscardURL: pages.ConfigSettingsURL(st.game.GetGameId(), st.cfg.GetConfigId()),
		},
		Fingerprint: configFingerprint(st.cfg),
		Name:        d.name,
		Image:       d.image,
		Args:        d.args,
		Entrypoint:  d.entrypoint,
		Command:     d.command,
	}
	set := map[string]bool{}
	for _, e := range d.env {
		set[e.key] = true
		s.Env = append(s.Env, pages.ConfigEnvRow{Key: e.key, Value: e.value, Source: components.SourceConfig, New: e.isNew, Overrides: st.overrides(e.key)})
	}
	for _, k := range sortedKeys(st.gameDefault) {
		if set[k] {
			continue
		}
		s.Env = append(s.Env, pages.ConfigEnvRow{Key: k, Value: st.gameDefault[k], Source: components.SourceGameDefault, Overrides: st.overrides(k)})
	}
	return s
}

// withErrors marks the view's fields with the draft's validation errors.
func withErrors(s pages.ConfigSettings, errs configDraftErrors) pages.ConfigSettings {
	s.NameError, s.ImageError = errs.name, errs.image
	i := 0
	for j := range s.Env {
		if s.Env[j].Source != components.SourceConfig {
			continue
		}
		s.Env[j].Error = errs.env[i]
		i++
	}
	return s
}

func (st *configPageState) overrides(key string) []pages.ConfigOverride {
	if key == "" {
		return nil
	}
	var out []pages.ConfigOverride
	for _, d := range st.deps {
		if v, ok := d.EnvPatch[key]; ok {
			out = append(out, pages.ConfigOverride{SGCID: d.SGC.GetServerGameConfigId(), ServerName: d.ServerName, Value: v})
		}
	}
	return out
}

// configFingerprint identifies a config's saved settings, so a save over a
// config changed since the draft was loaded is caught as a conflict.
func configFingerprint(cfg *manmanpb.GameConfig) string {
	h := sha256.New()
	write := func(s string) { fmt.Fprintf(h, "%d:%s;", len(s), s) }
	write(cfg.GetName())
	write(cfg.GetImage())
	write(cfg.GetArgsTemplate())
	write(strings.Join(cfg.GetEntrypoint(), "\x00"))
	write(strings.Join(cfg.GetCommand(), "\x00"))
	for _, k := range sortedKeys(cfg.GetEnvTemplate()) {
		write(k)
		write(cfg.GetEnvTemplate()[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// configSettingsContent renders saved settings for the conflict alert.
func configSettingsContent(cfg *manmanpb.GameConfig) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Name: %s\nImage: %s\nArgs: %s\n", cfg.GetName(), cfg.GetImage(), cfg.GetArgsTemplate())
	if len(cfg.GetEntrypoint()) > 0 {
		fmt.Fprintf(&b, "Entrypoint: %s\n", strings.Join(cfg.GetEntrypoint(), " "))
	}
	if len(cfg.GetCommand()) > 0 {
		fmt.Fprintf(&b, "Command: %s\n", strings.Join(cfg.GetCommand(), " "))
	}
	for _, k := range sortedKeys(cfg.GetEnvTemplate()) {
		fmt.Fprintf(&b, "%s=%s\n", k, cfg.GetEnvTemplate()[k])
	}
	return strings.TrimRight(b.String(), "\n")
}

// errConfigChanged is the conflict a save over a changed config gets.
func errConfigChanged() error {
	st, err := status.New(codes.FailedPrecondition, "config changed since the draft was loaded").WithDetails(&manmanpb.ScopeConflict{})
	if err != nil {
		return status.Error(codes.FailedPrecondition, "config changed since the draft was loaded")
	}
	return st.Err()
}

// buildConfigSettingsUpdate is the single update a save writes. Every
// settings path is explicit, so an emptied args, entrypoint or command
// clears rather than being skipped.
func buildConfigSettingsUpdate(configID int64, d configSettingsDraft) *manmanpb.UpdateGameConfigRequest {
	return &manmanpb.UpdateGameConfigRequest{
		ConfigId:     configID,
		Name:         d.name,
		Image:        d.image,
		ArgsTemplate: d.args,
		EnvTemplate:  d.envMap(),
		Entrypoint:   argLines(d.entrypoint),
		Command:      argLines(d.command),
		UpdatePaths:  []string{"name", "image", "args_template", "env_template", "entrypoint", "command"},
	}
}

// handleConfigSettings is /games/{gid}/configs/{cid}/settings, the Config
// page's settings editor: GET renders it saved (Discard); POST with op
// applies a draft op, and without one saves the draft. Every outcome
// re-renders the form, keeping the draft unless it saved.
func (app *App) handleConfigSettings(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	gameID, err1 := strconv.ParseInt(gameIDStr, 10, 64)
	configID, err2 := strconv.ParseInt(configIDStr, 10, 64)
	if err1 != nil || err2 != nil {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid game or config ID.")
		return
	}
	st, code, err := app.loadConfigPage(r, gameID, configID)
	if err != nil {
		log.Printf("ERROR: config %d settings: load: %v", configID, err)
		writeEditorToastError(w, r, code, "Could not load this config. Your draft is still on screen; try again.")
		return
	}
	data := st.data
	if r.Method == http.MethodGet {
		data.Settings = st.settingsView(st.savedDraft())
		writeConfigSettingsForm(w, r, data)
		return
	}
	if !data.IsAdmin {
		writeEditorToastError(w, r, http.StatusForbidden, "Only admins can change a config.")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeEditorToastError(w, r, http.StatusBadRequest, "The draft could not be read. Your edits are still on screen.")
		return
	}

	d := parseConfigSettingsDraft(r.PostForm)
	fingerprint := r.PostForm.Get("config_fingerprint")
	if op := r.PostForm.Get(components.EditorOpField); op != "" {
		if err := st.applyOp(&d, op); err != nil {
			log.Printf("WARNING: config %d settings: %v", configID, err)
		}
		data.Settings = st.settingsView(d)
		data.Settings.Fingerprint = fingerprint
		data.Settings.Frame.Changes = st.changes(d)
		if data.Settings.Frame.Changes > 0 {
			data.Settings.Frame.State = components.EditorDirty
		}
		writeConfigSettingsForm(w, r, data)
		return
	}

	view := st.settingsView(d)
	view.Fingerprint = fingerprint
	view.Frame.Changes = st.changes(d)
	if errs := validateConfigDraft(d); len(errs.list) > 0 {
		view = withErrors(view, errs)
		view.Frame.State = components.EditorInvalid
		view.Frame.Errors = errs.list
		data.Settings = view
		writeConfigSettingsForm(w, r, data)
		return
	}

	ctx := r.Context()
	overwrite := r.PostForm.Has(components.OverwriteVersionField)
	var current *manmanpb.GameConfig
	var saved *manmanpb.GameConfig
	res := saveEditorDraft(view.Frame, r.PostForm, func(int64) (int64, error) {
		cur, err := app.grpc.GetGameConfig(ctx, configID)
		if err != nil {
			return 0, err
		}
		current = cur
		if !overwrite && configFingerprint(cur) != fingerprint {
			return 0, errConfigChanged()
		}
		resp, err := app.grpc.GetAPI().UpdateGameConfig(ctx, buildConfigSettingsUpdate(configID, d))
		if err != nil {
			return 0, err
		}
		saved = resp.GetConfig()
		if saved == nil {
			saved = cur
		}
		return 0, nil
	}, nil)
	if saved == nil {
		log.Printf("WARNING: config %d settings: save: state=%d %s", configID, res.Frame.State, res.Frame.SaveError)
		view.Frame = res.Frame
		view.Frame.Changes = st.changes(d)
		if res.Frame.Conflict != nil && current != nil {
			res.Frame.Conflict.CurrentContent = configSettingsContent(current)
			view.Frame.Conflict = res.Frame.Conflict
		}
		data.Settings = view
		writeConfigSettingsForm(w, r, data)
		return
	}

	log.Printf("INFO: saved settings for config %d", configID)
	st.cfg = saved
	data.Config = saved
	data.Settings = st.settingsView(st.savedDraft())
	setToast(w, toastSuccess, "Saved "+saved.GetName()+". Deployments pick it up from their next start.")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := pages.ConfigSettingsForm(data).Render(ctx, w); err != nil {
		log.Printf("ERROR: render config settings form: %v", err)
	}
	if err := pages.ConfigPageHeader(data, true).Render(ctx, w); err != nil {
		log.Printf("ERROR: render config header: %v", err)
	}
}

// writeConfigSettingsForm writes the settings editor form alone, 200.
func writeConfigSettingsForm(w http.ResponseWriter, r *http.Request, data pages.ConfigPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := pages.ConfigSettingsForm(data).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: render config settings form: %v", err)
	}
}

// finishConfigPageDeploy answers a deploy from the Config page header: the
// deployments card swapped in place with a toast, or an error toast.
func (app *App) finishConfigPageDeploy(w http.ResponseWriter, r *http.Request, gameID, configID int64, sgc *manmanpb.ServerGameConfig, deployErr error) {
	if deployErr != nil {
		log.Printf("Error deploying config %d from the config page: %v", configID, deployErr)
		writeHTMXError(w, r, httpStatusForError(deployErr), "Deploy failed: "+grpcErrorMessage(deployErr))
		return
	}
	log.Printf("INFO: config %d deployed from the config page (deployment %d)", configID, sgc.GetServerGameConfigId())
	st, code, err := app.loadConfigPage(r, gameID, configID)
	if err != nil {
		writeHTMXError(w, r, code, "Deployed. Reload the page to see it.")
		return
	}
	server := "the server"
	for _, d := range st.data.Deployments {
		if d.SGCID == sgc.GetServerGameConfigId() {
			server = d.ServerName
		}
	}
	setToast(w, toastSuccess, "Deployed to "+server+". Start it from its deployment page.")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := pages.ConfigDeploymentsCard(st.data).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: render config deployments: %v", err)
	}
	if err := pages.ConfigDeploymentsBadge(st.data, true).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: render config deployments badge: %v", err)
	}
}
