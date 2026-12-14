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

	for _, want := range []string{
		`name="volumes[0].saved_name" value="world"`,
		`name="volumes[0].name" value="world2"`,
		`name="volumes[1].read_only" checked`,
		`<option value="named" selected>`,
		`name="volumes[0].has_backup" checked`,
		`name="volumes[0].cadence_minutes" value="30"`,
		`<option value="11" selected>Save world`,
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
		if !dataOp.MatchString(b) {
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
	if strings.Contains(html, "href=") {
		t.Error("volumes editor form must not link to file operations")
	}
}
