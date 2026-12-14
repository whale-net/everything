package pages

import (
	"regexp"
	"strings"
	"testing"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

func patchesEditorFixture(state components.EditorState) PatchesEditorData {
	url := components.ConfigPatchesEditorURL(7, 11, 31)
	return PatchesEditorData{
		Level:      PatchesEditorLevelConfig,
		OwnerName:  "Survival",
		StrategyID: 31,
		FileName:   "Server settings",
		TargetPath: "/config/settings.json",
		FileFormat: "json",
		Files: []PatchEditorFile{
			{StrategyID: 31, Name: "Server settings", TargetPath: "/config/settings.json", Format: "json", URL: url, Active: true},
			{StrategyID: 32, Name: "World", TargetPath: "/config/world.yaml", Format: "yaml", URL: components.ConfigPatchesEditorURL(7, 11, 32)},
		},
		Volumes:  []PatchEditorVolume{{VolumeID: 9, Name: "world (/data)"}},
		VolumeID: 9,
		Patches: []PatchEditorRow{
			{PatchID: 5, Content: "\n  {\"a\": 1}\n\t", Format: "json", Order: 1, Label: "first", VolumeID: 9, PathOverride: "cfg/settings.json"},
		},
		Frame: components.EditorFrameData{
			Scope:      "config:11:patches:31",
			Version:    4,
			SaveURL:    url,
			DiscardURL: url,
			State:      state,
		},
	}
}

// patchesBarSlot is the unsaved-bar slot's contents, excluding the clean-state
// <template> the tracker clones from.
func patchesBarSlot(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `data-editor-bar-slot`)
	if start < 0 {
		t.Fatalf("bar slot missing: %s", body)
	}
	end := strings.Index(body[start:], "</div>")
	if end < 0 {
		t.Fatalf("bar slot not closed")
	}
	return body[start : start+end]
}

func TestPatchesEditor_UnsavedBarOnlyWhenDirty(t *testing.T) {
	clean := renderPage(t, PatchesEditorForm(patchesEditorFixture(components.EditorClean)))
	if strings.Contains(patchesBarSlot(t, clean), "data-editor-unsaved-bar") {
		t.Errorf("clean editor must not render the unsaved bar in its slot")
	}
	if !strings.Contains(clean, `data-editor-dirty="false"`) {
		t.Errorf("clean editor must be marked not dirty")
	}

	for _, state := range []components.EditorState{components.EditorDirty, components.EditorInvalid, components.EditorSaveFailed, components.EditorConflict} {
		body := renderPage(t, PatchesEditorForm(patchesEditorFixture(state)))
		if !strings.Contains(patchesBarSlot(t, body), "data-editor-unsaved-bar") {
			t.Errorf("state %d: dirty editor must render the unsaved bar", state)
		}
		if !strings.Contains(body, `data-editor-dirty="true"`) {
			t.Errorf("state %d: dirty editor must be marked dirty", state)
		}
	}
}

var saveButtonRE = regexp.MustCompile(`<button[^>]*data-editor-save[^>]*>`)

func TestPatchesEditor_SaveDisabledOnParseError(t *testing.T) {
	data := patchesEditorFixture(components.EditorInvalid)
	data.Frame.Errors = []components.FieldError{{Field: "patches[0].patch_content", Message: "patch 1 is not valid JSON"}}
	body := renderPage(t, PatchesEditorForm(data))
	btn := saveButtonRE.FindString(body)
	if btn == "" || !strings.Contains(btn, "disabled") {
		t.Errorf("Save must be disabled on a parse error, got %q", btn)
	}
	if !strings.Contains(body, "patch 1 is not valid JSON") {
		t.Errorf("parse error must be shown")
	}

	// The client-side check is wired to each textarea's format and to Save.
	for _, want := range []string{`data-patch-parse-check`, `data-patch-format="json"`, `data-patch-parse-error`, `[data-editor-save]`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in editor form", want)
		}
	}

	dirty := renderPage(t, PatchesEditorForm(patchesEditorFixture(components.EditorDirty)))
	if btn := saveButtonRE.FindString(dirty); btn == "" || strings.Contains(btn, "disabled") {
		t.Errorf("Save must be enabled without errors, got %q", btn)
	}
}

func TestPatchesEditor_TextareaPreservesWhitespace(t *testing.T) {
	body := renderPage(t, PatchesEditorForm(patchesEditorFixture(components.EditorClean)))
	// The parser drops one newline after <textarea>, so the rendered one is
	// followed by the content's own leading newline.
	want := `data-patch-content data-patch-format="json" class="textarea font-mono text-sm w-full">` +
		"\n\n  {&#34;a&#34;: 1}\n\t</textarea>"
	if !strings.Contains(body, want) {
		t.Errorf("expected textarea %q, got: %s", want, body)
	}
}

func TestPatchesEditor_RowFields(t *testing.T) {
	body := renderPage(t, PatchesEditorForm(patchesEditorFixture(components.EditorClean)))
	for _, want := range []string{
		`name="patch_count" value="1"`,
		`name="expected_version" value="4"`,
		`name="patches.0.id" value="5"`,
		`name="patches.0.order" value="1"`,
		`name="patches.0.label" value="first"`,
		`name="patches.0.path_override" value="cfg/settings.json"`,
		`name="volume_id"`,
		`<option value="9" selected>world (/data)</option>`,
		`name="patches.0.disabled"`,
		`name="patches.0.remove"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in editor form", want)
		}
	}
}

func TestPatchesEditor_HistoryIsUnsupported(t *testing.T) {
	body := renderPage(t, PatchesEditorPage(patchesEditorFixture(components.EditorClean)))
	if !strings.Contains(body, `disabled aria-disabled="true">History</button>`) {
		t.Errorf("History must be an unsupported placeholder")
	}
}

func TestPatchesEditor_FileSwitcherIsGuarded(t *testing.T) {
	body := renderPage(t, PatchesEditorPage(patchesEditorFixture(components.EditorClean)))
	nav := body[strings.Index(body, `data-testid="patches-editor-files"`):]
	nav = nav[:strings.Index(nav, "</nav>")]
	if got := strings.Count(nav, "data-editor-scope-switch"); got != 2 {
		t.Errorf("scope-switch links = %d, want 2", got)
	}
	if !strings.Contains(nav, `href="`+components.ConfigPatchesEditorURL(7, 11, 32)+`"`) {
		t.Errorf("expected link to the other file, got: %s", nav)
	}
	if !strings.Contains(nav, `aria-current="page"`) {
		t.Errorf("active file must be marked")
	}
}

func TestDeploymentPage_FilePatchLinks(t *testing.T) {
	data := deploymentPageFixture(DeploymentTabSettings)
	data.Files = []DeploymentFileEntry{{ConfigFileEntry: ConfigFileEntry{StrategyID: 31, Name: "Server settings", TargetPath: "/config/settings.json", Format: "json"}, ConfigPatches: 2}}
	body := renderDeploymentPage(t, data)
	entry := rowByAttr(t, body, "data-file-strategy", "31", "</a>")
	if !strings.Contains(entry, `href="`+components.DeploymentPatchesEditorURL(7, 31)+`"`) {
		t.Errorf("expected deployment patch editor link, got: %s", entry)
	}
	if strings.Contains(entry, `data-unsupported="true"`) {
		t.Errorf("patch entry must be a live link, got: %s", entry)
	}
	if !strings.Contains(entry, ">2 config patches<") || !strings.Contains(entry, "No deployment patches") {
		t.Errorf("file entry should count its config and deployment patches, got: %s", entry)
	}
}
