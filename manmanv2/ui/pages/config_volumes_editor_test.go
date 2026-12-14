package pages

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

func volumesEditorTestData(state components.EditorState, errs []components.FieldError) ConfigVolumesEditorData {
	u := components.ConfigVolumesEditorURL(1, 3)
	return ConfigVolumesEditorData{
		Game:   &manmanpb.Game{GameId: 1, Name: "Valheim"},
		Config: &manmanpb.GameConfig{ConfigId: 3, GameId: 1, Name: "Survival"},
		Frame: components.EditorFrameData{
			Scope: "config:3:volumes", Version: 4, SaveURL: u, DiscardURL: u,
			State: state, Errors: errs, Changes: 1,
		},
		Volumes: []VolumeEditorRow{
			{VolumeID: 7, Name: "world", VolumeType: "bind", ContainerPath: "/data", SavedName: "world", SavedType: "bind",
				HasBackup: true, CadenceMinutes: 30, BackupPath: ".", BackupEnabled: true, PreBackupActionIDs: []int64{11, 99}},
			{VolumeID: 8, Name: "mods", VolumeType: "named", ContainerPath: "/data/mods", SavedName: "mods", SavedType: "named", ReadOnly: true},
			{VolumeType: "bind", BackupPath: ".", CadenceMinutes: 60, BackupEnabled: true},
		},
		Actions: []VolumeActionChoice{{ActionID: 11, Name: "Save world", Source: components.SourceConfig}},
	}
}

func renderVolumesEditorForm(t *testing.T, data ConfigVolumesEditorData) string {
	t.Helper()
	var buf bytes.Buffer
	if err := ConfigVolumesEditorForm(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

var barSlot = regexp.MustCompile(`(?s)<div data-editor-bar-slot>(.*?)</div>\s*<p`)

func TestConfigVolumesEditorForm_UnsavedBarOnlyWhenDirty(t *testing.T) {
	clean := renderVolumesEditorForm(t, volumesEditorTestData(components.EditorClean, nil))
	m := barSlot.FindStringSubmatch(clean)
	if m == nil {
		t.Fatalf("bar slot not found: %s", clean)
	}
	if strings.Contains(m[1], "data-editor-unsaved-bar") {
		t.Errorf("clean editor must not show the unsaved bar, got slot %q", m[1])
	}
	if !strings.Contains(clean, "<template data-editor-unsaved-template>") {
		t.Error("clean editor must carry the bar template for the client tracker")
	}

	dirty := renderVolumesEditorForm(t, volumesEditorTestData(components.EditorDirty, nil))
	m = barSlot.FindStringSubmatch(dirty)
	if m == nil || !strings.Contains(m[1], "data-editor-unsaved-bar") {
		t.Errorf("dirty editor must show the unsaved bar: %s", dirty)
	}
	if strings.Contains(m[1], "data-editor-save disabled") {
		t.Error("Save must be enabled on a valid dirty draft")
	}
}

func TestConfigVolumesEditorForm_OverlapDisablesSave(t *testing.T) {
	errs := []components.FieldError{{Field: "volumes[1].container_path", Message: `container path /data/mods overlaps volume "world" at /data`}}
	html := renderVolumesEditorForm(t, volumesEditorTestData(components.EditorInvalid, errs))
	for _, want := range []string{
		"data-editor-save disabled",
		"data-editor-validation-errors",
		"volumes[1].container_path",
		// The client guard re-checks overlaps on every edit and blocks submit.
		"data-volumes-overlap-guard",
		"data-volumes-overlap-alert",
		"b.disabled = true",
		"e.preventDefault()",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("expected %q in overlapping volumes editor", want)
		}
	}
}

func TestConfigVolumesEditorForm_RowFieldsAndAcks(t *testing.T) {
	data := volumesEditorTestData(components.EditorInvalid, nil)
	data.Volumes[0].Name = "world2"
	data.Volumes[0].NeedsIdentityAck = true
	data.Volumes[2].Name = "old"
	data.Volumes[2].NeedsReattachAck = true
	html := renderVolumesEditorForm(t, data)

	checked := map[string]string{
		"volumes[1].read_only":   "true",
		"volumes[1].volume_type": "named",
		"volumes[0].volume_type": "bind",
		"volumes[0].has_backup":  "true",
	}
	for name, value := range checked {
		if !inputChecked(html, name, value) {
			t.Errorf("expected %s=%s checked", name, value)
		}
	}
	if !optionSelected(html, "volumes[0].cadence_minutes", "30") {
		t.Error("expected the 30 minute cadence preset selected")
	}
	for _, want := range []string{
		`name="volumes[0].saved_name" value="world"`,
		`name="volumes[0].name" value="world2"`,
		`name="volumes[0].pre_backup_action_ids" value="11"`,
		`Save world`,
		`Action 99 (no longer available)`,
		`name="volumes[0].identity_ack" value="start_empty"`,
		"Each deployment will use a new, empty location. The old data stays on the host and is not cleaned up.",
		`name="volumes[2].reattach_ack"`,
		"Saving reattaches its existing data.",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("expected %q in volumes editor", want)
		}
	}
	// The unchanged volume's acknowledgement stays hidden; there is no
	// saved name for a new row so it gets none.
	if !regexp.MustCompile(`data-saved-name="mods"[^>]*hidden`).MatchString(html) {
		t.Error("unchanged volume's identity acknowledgement must be hidden")
	}
	if strings.Contains(html, `name="volumes[2].saved_name"`) || strings.Contains(html, `name="volumes[2].remove"`) {
		t.Error("a new volume has no saved identity and no remove control")
	}
}

// No control on the editor moves, browses, restores, copies or wipes data:
// those appear only as disabled "Not yet supported" controls.
func TestConfigVolumesEditorForm_NoEnabledDataOperations(t *testing.T) {
	data := volumesEditorTestData(components.EditorDirty, nil)
	data.Volumes[0].NeedsIdentityAck = true
	html := renderVolumesEditorForm(t, data)

	buttons := regexp.MustCompile(`(?s)<button[^>]*>.*?</button>`).FindAllString(html, -1)
	dataOp := regexp.MustCompile(`(?i)browse|restore|wipe|copy|move|files`)
	found := 0
	for _, b := range buttons {
		// Pre-backup step reorder/remove ops edit the draft, not data.
		if !dataOp.MatchString(b) || strings.Contains(b, "data-list-op") {
			continue
		}
		found++
		if !strings.Contains(b, " disabled") {
			t.Errorf("data operation control must be disabled: %s", b)
		}
		if strings.Contains(b, "hx-") || strings.Contains(b, "href") {
			t.Errorf("data operation control must not be wired: %s", b)
		}
	}
	if found < 2 {
		t.Errorf("expected Browse files and Move data as unsupported controls, found %d", found)
	}
	for _, m := range regexp.MustCompile(`hx-(post|get|put|delete)="([^"]*)"`).FindAllStringSubmatch(html, -1) {
		if m[2] != components.ConfigVolumesEditorURL(1, 3) {
			t.Errorf("unexpected htmx request target %q", m[2])
		}
	}
	for _, m := range regexp.MustCompile(`href="([^"]*)"`).FindAllStringSubmatch(html, -1) {
		if m[1] != components.ConfigActionsEditorURL(1, 3) {
			t.Errorf("volumes editor form must not link to file operations, got href %q", m[1])
		}
	}
}

// inputChecked reports whether the input name=value renders checked.
func inputChecked(html, name, value string) bool {
	for _, tag := range regexp.MustCompile(`<input[^>]*>`).FindAllString(html, -1) {
		if strings.Contains(tag, `name="`+name+`"`) && strings.Contains(tag, `value="`+value+`"`) && strings.Contains(tag, " checked") {
			return true
		}
	}
	return false
}

// optionSelected reports whether select name renders option value selected.
func optionSelected(html, name, value string) bool {
	re := regexp.MustCompile(`(?s)<select[^>]*name="` + regexp.QuoteMeta(name) + `"[^>]*>(.*?)</select>`)
	m := re.FindStringSubmatch(html)
	return m != nil && strings.Contains(m[1], `<option value="`+value+`" selected>`)
}

func TestConfigVolumesEditorForm_MasterDetailList(t *testing.T) {
	data := volumesEditorTestData(components.EditorClean, nil)
	data.Volumes = data.Volumes[:2]
	html := renderVolumesEditorForm(t, data)

	for _, want := range []string{
		`data-editor-layout="volumes-editor"`,
		`data-editor-item="volume-7"`,
		`data-editor-item="volume-8"`,
		`value="volume:add"`,
		"Backed up every 30m",
		"No backup",
		"Read-only",
		"Inside world",
		"Inside the world volume (/data).",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("expected %q in volumes list", want)
		}
	}
	if !regexp.MustCompile(`data-editor-detail="volume-8"[^>]*hidden`).MatchString(html) {
		t.Error("only the first volume's detail is shown by default")
	}
}

func TestConfigVolumesEditorForm_SelectedVolumeShown(t *testing.T) {
	data := volumesEditorTestData(components.EditorClean, nil)
	data.Selected = VolumeKeyForID(8)
	html := renderVolumesEditorForm(t, data)

	if !regexp.MustCompile(`data-editor-detail="volume-7"[^>]*hidden`).MatchString(html) {
		t.Error("the unselected volume's detail must be hidden")
	}
	if regexp.MustCompile(`data-editor-detail="volume-8"[^>]*hidden`).MatchString(html) {
		t.Error("the selected volume's detail must be shown")
	}
	if !strings.Contains(html, `name="selected" value="volume-8"`) {
		t.Error("the selection must post back with the draft")
	}
}

func TestConfigVolumesEditorForm_DetailControls(t *testing.T) {
	data := volumesEditorTestData(components.EditorClean, nil)
	data.Volumes[1].CadenceMinutes = 45
	html := renderVolumesEditorForm(t, data)

	// Type is picked with radio cards, read-only and backup with toggles.
	for _, re := range []string{
		`type="radio"[^>]*name="volumes\[0\]\.volume_type" value="bind"`,
		`type="radio"[^>]*name="volumes\[0\]\.volume_type" value="named"`,
		`type="checkbox"[^>]*name="volumes\[0\]\.read_only"[^>]*class="toggle`,
		`type="checkbox"[^>]*name="volumes\[0\]\.has_backup"[^>]*class="toggle`,
		`type="checkbox"[^>]*name="volumes\[0\]\.backup_enabled"[^>]*class="toggle`,
		`type="checkbox"[^>]*name="volumes\[0\]\.remove"[^>]*class="toggle`,
	} {
		if !regexp.MustCompile(re).MatchString(html) {
			t.Errorf("expected control matching %s", re)
		}
	}
	// Cadence presets, plus a saved interval that is not a preset.
	for _, v := range []string{"15", "30", "60", "360", "1440"} {
		if !strings.Contains(html, `<option value="`+v+`"`) {
			t.Errorf("expected cadence preset %s", v)
		}
	}
	if !optionSelected(html, "volumes[1].cadence_minutes", "45") {
		t.Error("a non-preset cadence must stay selected")
	}
	// Pre-backup steps are an ordered list with move and remove ops.
	for _, want := range []string{
		`value="volume.0.step:down:0"`,
		`value="volume.0.step:up:1"`,
		`value="volume.0.step:remove:1"`,
		`value="volume.0.step:add"`,
		`value="revert:0"`,
		`value="revert:2"`,
		"Discard new volume",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("expected %q", want)
		}
	}
}
