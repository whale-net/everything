package pages

import (
	"context"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

func renderActionsEditorForm(t *testing.T, data ActionsEditorData) string {
	t.Helper()
	var sb strings.Builder
	if err := ActionsEditorForm(data).Render(context.Background(), &sb); err != nil {
		t.Fatalf("ActionsEditorForm render failed: %v", err)
	}
	return sb.String()
}

func configActionsData(state components.EditorState) ActionsEditorData {
	game := func(id int64, name string) *manmanpb.ActionDefinition {
		return &manmanpb.ActionDefinition{ActionId: id, Name: name, Label: name, CommandTemplate: name + "-cmd"}
	}
	return ActionsEditorData{
		Level:    components.LevelConfig,
		GameID:   1,
		ConfigID: 3,
		Frame:    components.EditorFrameData{Scope: "game_config:3:actions", Version: 4, SaveURL: "/save", DiscardURL: "/save?fragment=form", State: state},
		Rows: []ActionEditorRow{
			{Kind: ActionRowInherited, GameActionID: 1, GameAction: game(1, "save")},
			{Kind: ActionRowInherited, GameActionID: 2, GameAction: game(2, "restart"), Action: &manmanpb.ActionDefinition{Name: "restart", Label: "Restart now"}},
			{Kind: ActionRowInherited, GameActionID: 3, GameAction: game(3, "stop"), Hidden: true},
			{Kind: ActionRowOwn, Action: &manmanpb.ActionDefinition{ActionId: 7, Name: "announce"}},
		},
	}
}

// rowMarkup returns the rendered <li> for the row named name.
func rowMarkup(t *testing.T, body, name string) string {
	t.Helper()
	start := strings.Index(body, `data-action-name="`+name+`"`)
	if start < 0 {
		t.Fatalf("row %q not rendered", name)
	}
	end := strings.Index(body[start:], "</li>")
	return body[start : start+end]
}

func TestActionsEditorForm_RowBadges(t *testing.T) {
	body := renderActionsEditorForm(t, configActionsData(components.EditorClean))

	cases := []struct {
		name     string
		want     []string
		dontWant []string
	}{
		{"save", []string{`data-action-badge="game-default"`, ">Override<"}, []string{`data-action-badge="overridden"`, `data-action-badge="hidden"`}},
		{"restart", []string{`data-action-badge="overridden"`, "Revert to game"}, []string{`data-action-badge="game-default"`, `data-action-badge="hidden"`}},
		{"stop", []string{`data-action-badge="game-default"`, `data-action-badge="hidden"`}, []string{`data-action-badge="overridden"`}},
		{"announce", []string{`data-action-badge="own"`, ">Config<"}, []string{`data-action-badge="game-default"`, `data-action-badge="hidden"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := rowMarkup(t, body, tc.name)
			for _, w := range tc.want {
				if !strings.Contains(row, w) {
					t.Errorf("row %q missing %q", tc.name, w)
				}
			}
			for _, w := range tc.dontWant {
				if strings.Contains(row, w) {
					t.Errorf("row %q unexpectedly has %q", tc.name, w)
				}
			}
		})
	}
}

func TestActionsEditorForm_UnsavedBarOnlyWhenDirty(t *testing.T) {
	clean := renderActionsEditorForm(t, configActionsData(components.EditorClean))
	slot := clean[strings.Index(clean, "data-editor-bar-slot"):]
	slot = slot[:strings.Index(slot, "</div>")]
	if strings.Contains(slot, "data-editor-unsaved-bar") {
		t.Errorf("clean editor renders the unsaved bar in its slot")
	}
	if strings.Contains(clean, "data-editor-leave-guard") {
		t.Errorf("clean editor arms the leave guard")
	}
	if !strings.Contains(clean, `data-editor-dirty="false"`) {
		t.Errorf("clean editor not marked clean")
	}

	for _, state := range []components.EditorState{components.EditorDirty, components.EditorInvalid, components.EditorConflict, components.EditorSaveFailed} {
		body := renderActionsEditorForm(t, configActionsData(state))
		slot := body[strings.Index(body, "data-editor-bar-slot"):]
		if !strings.Contains(slot[:strings.Index(slot, "data-action-row=")], "data-editor-unsaved-bar") {
			t.Errorf("state %v: unsaved bar not rendered in its slot", state)
		}
		if !strings.Contains(body, `data-editor-dirty="true"`) {
			t.Errorf("state %v: editor not marked dirty", state)
		}
	}
}

func TestActionsEditorForm_GameLevelHasNoInheritedControls(t *testing.T) {
	data := ActionsEditorData{
		Level: components.LevelGame,
		Frame: components.EditorFrameData{Scope: "game:1:actions", Version: 1, SaveURL: "/save"},
		Rows:  []ActionEditorRow{{Kind: ActionRowOwn, Action: &manmanpb.ActionDefinition{ActionId: 1, Name: "save"}}},
	}
	body := renderActionsEditorForm(t, data)
	for _, w := range []string{"Override", "Hide on this config", `data-action-badge="game-default"`} {
		if strings.Contains(body, w) {
			t.Errorf("game-level editor renders %q", w)
		}
	}
	if !strings.Contains(rowMarkup(t, body, "save"), ">Game<") {
		t.Errorf("game-level own action not badged Game")
	}
}
