package pages

import (
	"regexp"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

func gamePageFixture(isAdmin bool) GamePageData {
	return GamePageData{
		Workspace:       components.WorkspaceData{Layout: components.LayoutData{Title: "Valheim"}, Active: components.SectionGames},
		Game:            &manmanpb.Game{GameId: 7, Name: "Valheim", SteamAppId: "896660"},
		IsAdmin:         isAdmin,
		Rollup:          TreeRollup{Status: "running", Label: "2 running"},
		Running:         2,
		DeploymentCount: 3,
		Configs: []GameConfigRow{
			{ConfigID: 11, Name: "vanilla", Mods: []string{"QoL Plugins"}, Status: []TreeRollup{
				{Status: "running", Label: "1 running"}, {Status: "stopped", Label: "1 stopped"}}},
			{ConfigID: 12, Name: "modded-plus", Status: []TreeRollup{{Status: "running", Label: "1 running"}}},
		},
		Env: GameEnvForm{
			GameID: 7,
			Frame:  components.EditorFrameData{Scope: "game:7:env", SaveURL: GameDefaultEnvURL(7), DiscardURL: GameDefaultEnvURL(7)},
			Base:   "abc123",
			Rows: []GameEnvRow{
				{Key: "TZ", Value: "Etc/UTC"},
				{Key: "SERVER_PUBLIC", Value: "false", SetBy: []GameConfigLink{{Name: "vanilla", URL: components.ConfigPageURL(7, 11)}}},
			},
		},
		Actions: []GameActionRow{
			{Label: "Save world", Command: "save"},
			{Label: "Broadcast message", Command: "say {message}", OverriddenBy: []string{"vanilla"}},
			{Label: "Enable dev commands", Command: "devcommands", Confirms: true, HiddenBy: []string{"vanilla"}},
		},
		LibraryCount:    4,
		BackupSchedules: 2,
	}
}

// sectionByID returns the HTML of the <section id="..."> element.
func sectionByID(t *testing.T, body, id string) string {
	t.Helper()
	start := strings.Index(body, `<section id="`+id+`"`)
	if start < 0 {
		t.Fatalf("section %q not found in body: %s", id, body)
	}
	end := strings.Index(body[start:], "</section>")
	if end < 0 {
		t.Fatalf("section %q not closed", id)
	}
	return body[start : start+end]
}

// between returns body from the first marker up to the next end marker.
func between(t *testing.T, body, marker, end string) string {
	t.Helper()
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("%q not found in body: %s", marker, body)
	}
	stop := strings.Index(body[start:], end)
	if stop < 0 {
		t.Fatalf("%q not closed by %q", marker, end)
	}
	return body[start : start+stop]
}

func TestGamePage_RendersInWorkspaceShell(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	if !strings.Contains(body, `aria-label="Workspace"`) || !strings.Contains(body, `id="toast"`) {
		t.Errorf("expected the workspace shell with its toast region, got: %s", body)
	}
}

func TestGamePage_LevelPath(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	start := strings.Index(body, `aria-label="Level path"`)
	if start < 0 {
		t.Fatalf("expected a level path nav, got: %s", body)
	}
	nav := body[start : start+strings.Index(body[start:], "</nav>")]
	if !strings.Contains(nav, `href="/games"`) || !strings.Contains(nav, ">Games</a>") {
		t.Errorf("expected level path to start with Games linking to the tree, got: %s", nav)
	}
	if !regexp.MustCompile(`aria-current="page"[^>]*>.*<span>Valheim</span>`).MatchString(nav) {
		t.Errorf("expected the game as the current (unlinked) level path item, got: %s", nav)
	}
	if strings.Count(nav, "<a ") != 1 {
		t.Errorf("expected only Games to be linked in a game-level path, got: %s", nav)
	}
}

func TestGamePage_Header(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	header := between(t, body, `data-testid="game-header"`, "</header>")
	for _, want := range []string{
		components.LevelDotClass(components.LevelGame),
		">Valheim</h1>",
		`class="badge badge-soft badge-success" data-testid="game-rollup">2 running</span>`,
		`href="/games/7/configs/new" class="btn btn-primary">Add config</a>`,
	} {
		if !strings.Contains(header, want) {
			t.Errorf("expected %q in header, got: %s", want, header)
		}
	}
	if !regexp.MustCompile(`data-unsupported="true"><button[^>]*disabled[^>]*>History</button>`).MatchString(header) {
		t.Errorf("expected History only as a disabled unsupported control, got: %s", header)
	}
}

func TestGamePage_SectionOrder(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	last := -1
	for _, id := range []string{`id="game-configs"`, `id="game-default-env"`, `id="game-actions"`, `id="danger-zone"`, `id="game-details"`} {
		i := strings.Index(body, id)
		if i <= last {
			t.Fatalf("expected %s after the previous section (wireframe order), at %d <= %d", id, i, last)
		}
		last = i
	}
}

func TestGamePage_ConfigsTable(t *testing.T) {
	configs := between(t, renderPage(t, GamePage(gamePageFixture(true))), `id="game-configs"`, "</table>")
	for _, want := range []string{
		"<th>Config</th><th>Deployments</th><th>Mods</th>",
		`href="` + components.ConfigPageURL(7, 11) + `" class="link font-semibold">vanilla</a>`,
		`href="` + components.ConfigPageURL(7, 12) + `" class="link font-semibold">modded-plus</a>`,
		`class="badge badge-sm badge-soft badge-success">1 running</span>`,
		`class="badge badge-sm badge-soft badge-neutral">1 stopped</span>`,
		"QoL Plugins",
		`hx-post="/games/7/configs/11/duplicate"`,
		`hx-post="/games/7/configs/12/duplicate"`,
	} {
		if !strings.Contains(configs, want) {
			t.Errorf("expected %q in configs table, got: %s", want, configs)
		}
	}
	row := between(t, configs, `data-config-row="12"`, "</tr>")
	if !strings.Contains(row, `text-base-content/70">None</span>`) {
		t.Errorf("expected None for a config without mods, got: %s", row)
	}
}

func TestGamePage_ConfigsEmpty(t *testing.T) {
	data := gamePageFixture(true)
	data.Configs = nil
	configs := between(t, renderPage(t, GamePage(data)), `id="game-configs"`, "</div></div>")
	if !strings.Contains(configs, "No configs yet.") || strings.Contains(configs, "<table") {
		t.Errorf("expected the empty state and no table, got: %s", configs)
	}
}

func TestGameDefaultEnvForm_EditableInPlace(t *testing.T) {
	body := renderPage(t, GameDefaultEnvForm(gamePageFixture(true).Env))
	for _, want := range []string{
		`data-editor-scope="game:7:env"`,
		`hx-post="/games/7/default-env"`,
		`hx-swap="outerHTML"`,
		`name="env_base" value="abc123" data-editor-ignore`,
		`name="env.0.key" value="TZ"`,
		`name="env.0.value" value="Etc/UTC"`,
		`name="env.1.value" value="false"`,
		`aria-label="Default value for SERVER_PUBLIC"`,
		`href="` + components.ConfigPageURL(7, 11) + `" class="link">vanilla</a>`,
		`id="game-env-pending-7" class="htmx-indicator`,
		`class="fieldset"`,
		`name="new_key"`,
		`name="op" value="env-add"`,
		"<th>Variable</th><th>Default</th><th>Set by configs</th>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in default environment editor, got: %s", want, body)
		}
	}
	tz := between(t, body, `data-env-key="TZ"`, "</tr>")
	if !strings.Contains(tz, `text-base-content/70">None</span>`) {
		t.Errorf("expected None for a default no config sets, got: %s", tz)
	}
	if strings.Contains(body, "data-editor-unsaved-bar class") && !strings.Contains(body, "<template data-editor-unsaved-template>") {
		t.Errorf("expected no unsaved bar at rest, got: %s", body)
	}
}

// A rejected draft re-renders with the typed values and the errors inline.
func TestGameDefaultEnvForm_ErrorsKeepInput(t *testing.T) {
	f := gamePageFixture(true).Env
	f.Rows[0].Value = "Mars/Olympus"
	f.Rows[0].Error = "Not a known time zone."
	f.NewKey, f.NewValue, f.NewKeyError = "1BAD", "typed value", "Use letters, digits and underscores, not starting with a digit."
	f.Frame.State = components.EditorInvalid
	f.Frame.Errors = []components.FieldError{{Field: "new_key", Message: f.NewKeyError}}
	body := renderPage(t, GameDefaultEnvForm(f))
	for _, want := range []string{
		`value="Mars/Olympus" class="input input-sm font-mono input-error"`,
		"Not a known time zone.",
		`value="1BAD"`,
		`value="typed value"`,
		f.NewKeyError,
		"{ adding: true }",
		"data-editor-unsaved-bar",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rejected draft, got: %s", want, body)
		}
	}
}

func TestGamePage_ActionsList(t *testing.T) {
	actions := between(t, renderPage(t, GamePage(gamePageFixture(true))), `id="game-actions"`, "</ul>")
	if !strings.Contains(actions, `href="`+components.GameActionsEditorURL(7)+`"`) {
		t.Errorf("expected actions editor link, got: %s", actions)
	}
	if got := strings.Count(actions, "data-action-row"); got != 3 {
		t.Errorf("expected 3 action rows, got %d: %s", got, actions)
	}
	for _, want := range []string{
		`<span class="font-medium">Save world</span> <span class="font-mono text-base-content/70">save</span>`,
		"say {message}",
		">Game</span>",
		`badge badge-sm badge-ghost">Confirms</span>`,
		"overridden by vanilla",
		"hidden by vanilla",
	} {
		if !strings.Contains(actions, want) {
			t.Errorf("expected %q in actions list, got: %s", want, actions)
		}
	}
}

func TestGamePage_ActionsEmpty(t *testing.T) {
	data := gamePageFixture(true)
	data.Actions = nil
	body := renderPage(t, GamePage(data))
	actions := between(t, body, `id="game-actions"`, `id="danger-zone"`)
	if !strings.Contains(actions, "No game commands yet.") || strings.Contains(actions, "data-action-row") {
		t.Errorf("expected the empty state, got: %s", actions)
	}
}

func TestGamePage_RailLibrariesAndBackups(t *testing.T) {
	rail := between(t, renderPage(t, GamePage(gamePageFixture(true))), `id="game-details"`, "</aside>")
	for _, want := range []string{
		`href="/workshop" class="link" data-rail="libraries">4 in Workshop</a>`,
		`href="/backups?tab=schedules" class="link" data-rail="backups">2 schedules</a>`,
		"<dd>2</dd>",
		`href="/games/7/edit"`,
	} {
		if !strings.Contains(rail, want) {
			t.Errorf("expected %q in rail, got: %s", want, rail)
		}
	}
}

// Delete stays disabled until the acknowledgement checkbox is ticked.
func TestGamePage_DeleteNeedsAcknowledgement(t *testing.T) {
	zone := between(t, renderPage(t, GamePage(gamePageFixture(true))), `id="danger-zone"`, "</form>")
	for _, want := range []string{
		`hx-post="/games/7/delete"`,
		`x-data="{ ack: false }"`,
		`type="checkbox" name="acknowledge" value="1" class="checkbox" x-model="ack"`,
		"I understand 2 running servers stop now",
		"Delete Valheim, its 2 configs, and their 3 deployments.",
	} {
		if !strings.Contains(zone, want) {
			t.Errorf("expected %q in danger zone, got: %s", want, zone)
		}
	}
	button := between(t, zone, `id="game-delete"`, ">")
	if !strings.Contains(button, " disabled") || !strings.Contains(button, `:disabled="!ack"`) {
		t.Errorf("expected Delete disabled until acknowledged, got: %s", button)
	}
}

func TestGamePage_DangerAckWithNothingRunning(t *testing.T) {
	data := gamePageFixture(true)
	data.Running = 0
	zone := between(t, renderPage(t, GamePage(data)), `id="danger-zone"`, "</form>")
	if !strings.Contains(zone, "I understand Valheim and its configs are deleted") {
		t.Errorf("expected the no-running acknowledgement, got: %s", zone)
	}
}

func TestGamePage_NonAdminHasNoDangerZoneOrEdit(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(false)))
	if strings.Contains(body, "/games/7/delete") || strings.Contains(body, `id="danger-zone"`) {
		t.Errorf("expected no danger zone for non-admins, got: %s", body)
	}
	if strings.Contains(body, `id="game-edit"`) {
		t.Errorf("expected no edit link for non-admins, got: %s", body)
	}
}

func TestGameFormPage_CreateInWorkspaceShell(t *testing.T) {
	f := GameFormFromGame(nil)
	f.Workspace = components.WorkspaceData{Active: components.SectionGames}
	body := renderPage(t, GameFormPage(f))
	for _, want := range []string{
		`aria-label="Workspace"`,
		">New game</h1>",
		`hx-post="/games/create"`,
		`class="fieldset"`,
		`<span class="fieldset-legend">Name</span>`,
		"Create game",
		`href="/games" class="btn btn-ghost">Cancel</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in create form, got: %s", want, body)
		}
	}
}

func TestGameFormPage_EditPrefillsAndPostsToEdit(t *testing.T) {
	f := GameFormFromGame(&manmanpb.Game{GameId: 7, Name: "Valheim", SteamAppId: "896660",
		Metadata: &manmanpb.GameMetadata{Genre: "Survival", Tags: []string{"co-op", "viking"}}})
	body := renderPage(t, GameFormPage(f))
	for _, want := range []string{
		">Edit Valheim</h1>",
		`hx-post="/games/7/edit"`,
		`value="896660"`,
		`value="Survival"`,
		`value="co-op, viking"`,
		"Save game",
		`href="/games/7" class="btn btn-ghost">Cancel</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in edit form, got: %s", want, body)
		}
	}
}

func TestGameForm_ErrorKeepsInput(t *testing.T) {
	f := GameFormData{GameID: 7, SavedName: "Valheim", Name: "", SteamAppID: "typed-id", Errors: map[string]string{"name": "Name the game."}}
	body := renderPage(t, GameForm(f))
	if !strings.Contains(body, `value="typed-id"`) || !strings.Contains(body, "Name the game.") {
		t.Errorf("expected typed input and inline error, got: %s", body)
	}
	if !strings.Contains(body, `id="game-form"`) || !strings.Contains(body, `hx-swap="outerHTML"`) {
		t.Errorf("expected the form to swap itself in place, got: %s", body)
	}
}
