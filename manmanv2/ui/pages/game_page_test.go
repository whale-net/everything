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
		Layout:  components.LayoutData{Title: "Valheim"},
		Game:    &manmanpb.Game{GameId: 7, Name: "Valheim", SteamAppId: "896660"},
		IsAdmin: isAdmin,
		DefaultEnv: []GameEnvVar{
			{Key: "SERVER_PUBLIC", Value: "1"},
			{Key: "TZ", Value: "UTC"},
		},
		Configs: []GameConfigRow{
			{ConfigID: 11, Name: "Survival", Image: "valheim:latest", DeploymentCount: 2},
			{ConfigID: 12, Name: "Hardcore", Image: "valheim:hc", DeploymentCount: 1},
		},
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

func TestGamePage_HeaderGameLevel(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	header := body[strings.Index(body, "<header class=\"flex flex-wrap"):]
	header = header[:strings.Index(header, "</header>")]
	if !strings.Contains(header, components.LevelDotClass(components.LevelGame)) {
		t.Errorf("expected Game level dot in header, got: %s", header)
	}
	if !strings.Contains(header, ">Game</span>") || !strings.Contains(header, ">Valheim</h1>") {
		t.Errorf("expected Game label and game name in header, got: %s", header)
	}
}

func TestGamePage_DefaultEnvWithGameDefaultBadges(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	env := sectionByID(t, body, "game-default-env")

	for _, want := range []string{"SERVER_PUBLIC", "TZ", "UTC"} {
		if !strings.Contains(env, want) {
			t.Errorf("expected %q in default environment, got: %s", want, env)
		}
	}
	if got := strings.Count(env, ">Game default</span>"); got != 2 {
		t.Errorf("expected one Game default badge per variable (2), got %d: %s", got, env)
	}
}

func TestGamePage_DefaultEnvEmpty(t *testing.T) {
	data := gamePageFixture(true)
	data.DefaultEnv = nil
	env := sectionByID(t, renderPage(t, GamePage(data)), "game-default-env")
	if !strings.Contains(env, "No default environment variables.") {
		t.Errorf("expected empty-state copy, got: %s", env)
	}
	if strings.Contains(env, "Game default</span>") {
		t.Errorf("expected no badges with no variables, got: %s", env)
	}
}

func TestGamePage_ConfigsLinkToConfigPages(t *testing.T) {
	configs := sectionByID(t, renderPage(t, GamePage(gamePageFixture(true))), "game-configs")
	for _, want := range []string{
		`href="` + components.ConfigPageURL(7, 11) + `"`,
		`href="` + components.ConfigPageURL(7, 12) + `"`,
		"Survival", "Hardcore", "2 deployments", "1 deployment<",
	} {
		if !strings.Contains(configs, want) {
			t.Errorf("expected %q in configs list, got: %s", want, configs)
		}
	}
}

func TestGamePage_ActionsEditorLink(t *testing.T) {
	actions := sectionByID(t, renderPage(t, GamePage(gamePageFixture(true))), "game-actions")
	if !strings.Contains(actions, `href="`+components.GameActionsEditorURL(7)+`"`) {
		t.Errorf("expected actions editor link, got: %s", actions)
	}
}

// TestGamePage_DeleteOnlyInsideConfirm guards that the delete POST is reachable
// only from the hidden confirm step of the danger zone.
func TestGamePage_DeleteOnlyInsideConfirm(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	if got := strings.Count(body, `action="/games/7/delete"`); got != 1 {
		t.Fatalf("expected exactly one delete form, got %d: %s", got, body)
	}
	zone := sectionByID(t, body, "danger-zone")
	confirmStart := strings.Index(zone, `id="game-delete-confirm"`)
	if confirmStart < 0 {
		t.Fatalf("expected a delete confirm step, got: %s", zone)
	}
	confirm := zone[confirmStart:]
	if !strings.Contains(confirm, `action="/games/7/delete"`) {
		t.Errorf("expected the delete form inside the confirm step, got: %s", zone)
	}
	confirmTag := zone[confirmStart : confirmStart+strings.Index(zone[confirmStart:], ">")]
	if !strings.Contains(confirmTag, `x-show="confirmDelete"`) {
		t.Errorf("expected the confirm step hidden until confirmed, got: %s", confirmTag)
	}
	if strings.Contains(zone[:confirmStart], "/delete") {
		t.Errorf("expected no delete action before the confirm step, got: %s", zone)
	}
}

func TestGamePage_NonAdminHasNoDangerZoneOrEdit(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(false)))
	if strings.Contains(body, "/games/7/delete") || strings.Contains(body, `id="danger-zone"`) {
		t.Errorf("expected no danger zone for non-admins, got: %s", body)
	}
	if strings.Contains(body, `id="game-edit"`) {
		t.Errorf("expected no edit form for non-admins, got: %s", body)
	}
}

func TestGamePage_HistoryIsUnsupported(t *testing.T) {
	body := renderPage(t, GamePage(gamePageFixture(true)))
	if !regexp.MustCompile(`data-unsupported="true"><button[^>]*disabled[^>]*>History</button>`).MatchString(body) {
		t.Errorf("expected History only as a disabled unsupported control, got: %s", body)
	}
}
