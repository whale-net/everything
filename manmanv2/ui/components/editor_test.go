package components

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
)

func renderEditorFrame(t *testing.T, data EditorFrameData) string {
	t.Helper()
	child := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		_, err := io.WriteString(w, `<textarea name="patch_content">  draft body  </textarea>`)
		return err
	})
	var buf bytes.Buffer
	ctx := templ.WithChildren(context.Background(), child)
	if err := EditorFrame(data).Render(ctx, &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

// outsideTemplate strips the clean-state <template> so assertions only see
// markup that is live in the DOM.
func outsideTemplate(html string) string {
	start := strings.Index(html, "<template data-editor-unsaved-template>")
	if start < 0 {
		return html
	}
	end := strings.Index(html[start:], "</template>")
	if end < 0 {
		return html[:start]
	}
	return html[:start] + html[start+end+len("</template>"):]
}

func baseFrame() EditorFrameData {
	return EditorFrameData{
		Scope:      "config:12:patches:3",
		Version:    7,
		SaveURL:    "/configs/12/patches/3",
		DiscardURL: "/configs/12/patches/3",
	}
}

// Test plan #7: the unsaved bar and leave guard are absent at rest.
func TestEditorFrame_CleanHasNoUnsavedBarOrLeaveGuard(t *testing.T) {
	html := renderEditorFrame(t, baseFrame())
	live := outsideTemplate(html)

	if strings.Contains(live, "<div data-editor-unsaved-bar") {
		t.Errorf("clean frame renders a live unsaved bar:\n%s", live)
	}
	if strings.Contains(html, "<script data-editor-leave-guard") {
		t.Errorf("clean frame renders the leave guard")
	}
	if !strings.Contains(html, `data-editor-dirty="false"`) {
		t.Errorf("clean frame not marked clean")
	}
	if !strings.Contains(html, "<template data-editor-unsaved-template>") {
		t.Errorf("clean frame lacks the unsaved bar template the tracker clones")
	}
	if !strings.Contains(html, `name="expected_version" value="7"`) {
		t.Errorf("hidden expected_version missing")
	}
	if !strings.Contains(html, "data-editor-tracker") {
		t.Errorf("tracker script missing")
	}
	if !strings.Contains(html, "  draft body  ") {
		t.Errorf("children not rendered verbatim")
	}
}

// Test plan #7: every dirty state renders the bar and arms the leave guard.
func TestEditorFrame_DirtyStatesRenderBarAndLeaveGuard(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*EditorFrameData)
		marker string
	}{
		{"dirty", func(d *EditorFrameData) { d.State = EditorDirty; d.Changes = 2 }, "2 changes"},
		{"invalid", func(d *EditorFrameData) {
			d.State = EditorInvalid
			d.Errors = []FieldError{{Field: "patch_content", Message: "not valid JSON"}}
		}, "data-editor-validation-errors"},
		{"save failed", func(d *EditorFrameData) {
			d.State = EditorSaveFailed
			d.SaveError = "the control API did not answer."
		}, "data-editor-retry"},
		{"conflict", func(d *EditorFrameData) {
			d.State = EditorConflict
			d.Conflict = &EditorConflictInfo{
				CurrentVersion: 8,
				SavedBy:        "alice",
				SavedAt:        time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC),
				CurrentContent: `{"a":1}`,
			}
		}, "data-editor-conflict-current"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := baseFrame()
			tc.mutate(&d)
			html := renderEditorFrame(t, d)
			live := outsideTemplate(html)
			if !strings.Contains(live, "<div data-editor-unsaved-bar") {
				t.Errorf("dirty frame lacks unsaved bar")
			}
			if !strings.Contains(html, "<script data-editor-leave-guard") {
				t.Errorf("dirty frame lacks leave guard")
			}
			if strings.Contains(html, "<template data-editor-unsaved-template>") {
				t.Errorf("dirty frame should not carry the clean template")
			}
			if !strings.Contains(html, `data-editor-dirty="true"`) {
				t.Errorf("dirty frame not marked dirty")
			}
			if !strings.Contains(html, tc.marker) {
				t.Errorf("missing %q", tc.marker)
			}
			if !strings.Contains(html, "  draft body  ") {
				t.Errorf("draft not rendered verbatim")
			}
		})
	}
}

func TestEditorFrame_ValidationErrorsDisableSaveWarningsDoNot(t *testing.T) {
	d := baseFrame()
	d.State = EditorInvalid
	d.Errors = []FieldError{{Message: "bad"}}
	html := renderEditorFrame(t, d)
	if !strings.Contains(html, `data-editor-save disabled`) {
		t.Errorf("Save not disabled with blocking errors:\n%s", html)
	}

	d = baseFrame()
	d.State = EditorDirty
	d.Warnings = []string{"port overlaps another deployment"}
	html = renderEditorFrame(t, d)
	if strings.Contains(html, `data-editor-save disabled`) {
		t.Errorf("Save disabled by warnings only")
	}
	if !strings.Contains(html, "data-editor-validation-warnings") {
		t.Errorf("warnings not rendered")
	}
}

func TestEditorFrame_ConflictShowsWhoAndWhen(t *testing.T) {
	d := baseFrame()
	d.State = EditorConflict
	d.Conflict = &EditorConflictInfo{
		CurrentVersion: 8,
		SavedBy:        "alice",
		SavedAt:        time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC),
		CurrentContent: "port = 1234",
	}
	html := renderEditorFrame(t, d)
	for _, want := range []string{"alice saved v8", "2026-12-01 10:30 UTC", "port = 1234"} {
		if !strings.Contains(html, want) {
			t.Errorf("conflict alert missing %q", want)
		}
	}
}

func TestEditorFrameData_ChangeLabel(t *testing.T) {
	for n, want := range map[int]string{0: "Unsaved changes", 1: "1 change", 3: "3 changes"} {
		if got := (EditorFrameData{Changes: n}).ChangeLabel(); got != want {
			t.Errorf("ChangeLabel(%d) = %q, want %q", n, got, want)
		}
	}
}
