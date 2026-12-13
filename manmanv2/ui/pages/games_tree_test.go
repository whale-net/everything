package pages

import (
	"regexp"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// Fixture: Valheim (healthy) sorts alphabetically after Ark, but Ark's only
// deployment is running while Valheim's "Hardcore" config has a crashed
// deployment, so Valheim must sort first. Ark/Vanilla is paired (one
// deployment); Valheim/Hardcore is split (two deployments).
func treeDep(sgcID, serverID int64, serverName, status string) TreeDeploymentRow {
	var latest *manmanpb.Session
	if status != "" {
		latest = &manmanpb.Session{SessionId: sgcID * 10, ServerGameConfigId: sgcID, Status: status}
	}
	return TreeDeploymentRow{
		Deployment: &manmanpb.ServerGameConfig{ServerGameConfigId: sgcID, ServerId: serverID},
		Server:     &manmanpb.Server{ServerId: serverID, Name: serverName},
		Latest:     latest,
		Status:     TreeDeploymentStatus(latest),
		Actions:    components.ComputeDeploymentActions(latest),
	}
}

func treeFixture() []TreeGameRow {
	games := []TreeGameRow{
		{
			Game: &manmanpb.Game{GameId: 1, Name: "Ark"},
			Configs: []TreeConfigRow{{
				Config:      &manmanpb.GameConfig{ConfigId: 10, GameId: 1, Name: "Vanilla"},
				Deployments: []TreeDeploymentRow{treeDep(100, 7, "alpha-box", "running")},
				Backups:     []TreeBackupOption{{BackupConfigID: 900, Label: "saves"}},
			}},
		},
		{
			Game: &manmanpb.Game{GameId: 2, Name: "Valheim"},
			Configs: []TreeConfigRow{
				{
					Config:      &manmanpb.GameConfig{ConfigId: 20, GameId: 2, Name: "Casual"},
					Deployments: []TreeDeploymentRow{treeDep(200, 7, "alpha-box", "stopped")},
				},
				{
					Config: &manmanpb.GameConfig{ConfigId: 21, GameId: 2, Name: "Hardcore"},
					Deployments: []TreeDeploymentRow{
						treeDep(210, 7, "alpha-box", "running"),
						treeDep(211, 8, "zeta-box", "crashed"),
					},
				},
				{Config: &manmanpb.GameConfig{ConfigId: 22, GameId: 2, Name: "Empty"}},
			},
		},
	}
	SortGamesTree(games)
	return games
}

func TestSortGamesTree_CrashedSubtreeSortsFirst(t *testing.T) {
	games := treeFixture()

	if got := games[0].Game.GetName(); got != "Valheim" {
		t.Fatalf("games[0] = %q, want Valheim (contains a crashed deployment)", got)
	}
	if got := games[0].Configs[0].Config.GetName(); got != "Hardcore" {
		t.Errorf("Valheim configs[0] = %q, want Hardcore (crashed subtree above Casual/Empty)", got)
	}
	if got := games[0].Configs[0].Deployments[0].ID(); got != 211 {
		t.Errorf("Hardcore deployments[0] = %d, want 211 (crashed above running)", got)
	}
	if got := games[0].Configs[1].Config.GetName(); got != "Casual" {
		t.Errorf("Valheim configs[1] = %q, want Casual (healthy siblings by name)", got)
	}
	if r := games[0].Rollup(); r.Status != "crashed" || r.Label != "1 crashed" {
		t.Errorf("Valheim rollup = %+v, want crashed / \"1 crashed\"", r)
	}
}

func TestSortGamesTree_PairedFlag(t *testing.T) {
	games := treeFixture()
	byName := map[string]TreeConfigRow{}
	for _, g := range games {
		for _, c := range g.Configs {
			byName[c.Config.GetName()] = c
		}
	}
	for name, want := range map[string]bool{"Vanilla": true, "Casual": true, "Hardcore": false, "Empty": false} {
		if got := byName[name].Paired; got != want {
			t.Errorf("config %s Paired = %v, want %v", name, got, want)
		}
	}
}

func renderTree(t *testing.T, sel TreeSelection) string {
	t.Helper()
	games := treeFixture()
	q := ResolveQuickLook(games, sel)
	q.Servers = []*manmanpb.Server{{ServerId: 7, Name: "alpha-box"}}
	return renderPage(t, GamesWorkspace(GamesTreeData{Games: games, Selection: sel, QuickLook: q}))
}

func TestGamesTree_RenderOrderAndStatusBadges(t *testing.T) {
	body := renderTree(t, TreeSelection{})

	valheim := strings.Index(body, `data-row="game" data-id="2"`)
	ark := strings.Index(body, `data-row="game" data-id="1"`)
	if valheim < 0 || ark < 0 || valheim > ark {
		t.Errorf("expected Valheim (crashed subtree) rendered before Ark; valheim=%d ark=%d", valheim, ark)
	}
	if !strings.Contains(body, `data-row="game" data-id="2" data-attention="true"`) {
		t.Errorf("expected Valheim row flagged for attention")
	}
	for _, want := range []string{">1 crashed<", ">crashed<", ">running<", ">stopped<", ">not deployed<"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected status badge %q in tree", want)
		}
	}
}

func TestGamesTree_PairedVsSplitRows(t *testing.T) {
	body := renderTree(t, TreeSelection{})

	if !strings.Contains(body, `data-row="config" data-id="10" data-paired="true"`) {
		t.Errorf("expected Vanilla (1 deployment) to render as a paired row")
	}
	if !strings.Contains(body, `data-row="config" data-id="21" data-paired="false"`) {
		t.Errorf("expected Hardcore (2 deployments) to render as a split row")
	}
	// Split config: its own config row plus one row per deployment.
	for _, want := range []string{`data-sel="config:21"`, `data-row="deployment" data-id="210"`, `data-row="deployment" data-id="211"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected split row markup %q", want)
		}
	}
	// Paired config selects the deployment, never a separate config row.
	if strings.Contains(body, `data-sel="config:10"`) {
		t.Errorf("paired config must not render its own config row selector")
	}
	if !strings.Contains(body, `data-sel="deployment:100"`) {
		t.Errorf("expected paired row to select deployment:100")
	}
	if n := strings.Count(body, ">Paired<"); n != 2 {
		t.Errorf("expected 2 Paired tags (Vanilla, Casual), got %d", n)
	}
	if !strings.Contains(body, "Not running anywhere yet.") {
		t.Errorf("expected empty config hint for Empty config")
	}
}

func TestQuickLook_EmptySelectionHint(t *testing.T) {
	body := renderPage(t, QuickLookPane(ResolveQuickLook(treeFixture(), TreeSelection{})))
	if !strings.Contains(body, `data-quick-look="hint"`) {
		t.Errorf("expected hint for empty selection, got: %s", body)
	}
	if strings.Contains(body, "data-expanded=") || strings.Contains(body, "data-ancestor=") {
		t.Errorf("empty selection must not render ancestors or an expanded block")
	}
}

func TestQuickLook_MissingSelection(t *testing.T) {
	body := renderPage(t, QuickLookPane(ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelGame, ID: 999})))
	if !strings.Contains(body, `data-quick-look="missing"`) {
		t.Errorf("expected missing notice for unknown id, got: %s", body)
	}
}

var ancestorRe = regexp.MustCompile(`data-ancestor="([a-z]+)"`)

func ancestors(body string) []string {
	var out []string
	for _, m := range ancestorRe.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestQuickLook_SelectionKinds(t *testing.T) {
	cases := []struct {
		name      string
		sel       TreeSelection
		ancestors []string
		expanded  string
		want      []string
	}{
		{
			name:     "game",
			sel:      TreeSelection{Kind: components.LevelGame, ID: 2},
			expanded: "game",
			want:     []string{`href="/games/2"`, "Open game page", `href="/games/2/configs/new"`},
		},
		{
			name:      "config",
			sel:       TreeSelection{Kind: components.LevelConfig, ID: 21},
			ancestors: []string{"game"},
			expanded:  "config",
			want:      []string{`href="/games/2/configs/21"`, "Open config page", `action="/games/2/configs/21/deploy"`, `data-host-badge`, ">zeta-box<"},
		},
		{
			name:      "deployment split",
			sel:       TreeSelection{Kind: components.LevelDeployment, ID: 211},
			ancestors: []string{"game", "config"},
			expanded:  "deployment",
			want:      []string{`href="/deployments/211"`, "Open deployment page", `data-host-badge`, `href="/infrastructure?manage=8"`, ">zeta-box<"},
		},
		{
			name:      "deployment paired",
			sel:       TreeSelection{Kind: components.LevelDeployment, ID: 100},
			ancestors: []string{"game", "config"},
			expanded:  "deployment",
			want:      []string{`data-paired="true"`, "Paired: only used by alpha-box", `href="/games/1/configs/10"`, `data-host-badge`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := ResolveQuickLook(treeFixture(), tc.sel)
			body := renderPage(t, QuickLookPane(q))

			if got := ancestors(body); strings.Join(got, ",") != strings.Join(tc.ancestors, ",") {
				t.Errorf("ancestors = %v, want %v", got, tc.ancestors)
			}
			if n := strings.Count(body, "data-expanded="); n != 1 {
				t.Errorf("expected exactly one expanded block, got %d", n)
			}
			if !strings.Contains(body, `data-expanded="`+tc.expanded+`"`) {
				t.Errorf("expected expanded %q block, got: %s", tc.expanded, body)
			}
			for _, w := range tc.want {
				if !strings.Contains(body, w) {
					t.Errorf("expected %q in quick look, got: %s", w, body)
				}
			}
		})
	}
}

func TestQuickLook_AncestorRowsSelectTheirLevel(t *testing.T) {
	body := renderPage(t, QuickLookPane(ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelDeployment, ID: 211})))
	for _, want := range []string{
		`hx-get="/games?sel=game%3A2&amp;pane=1"`,
		`hx-get="/games?sel=config%3A21&amp;pane=1"`,
		`hx-target="#quick-look-pane"`,
		`hx-push-url="/games?sel=config%3A21"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected ancestor selection attr %q, got: %s", want, body)
		}
	}
}

func TestGamesTree_ControlsTargetRoutes(t *testing.T) {
	body := renderTree(t, TreeSelection{Kind: components.LevelDeployment, ID: 100})

	for _, want := range []string{
		`href="/games/new"`,                                  // create game
		`href="/games/1/configs/new"`,                        // create config
		`action="/sessions/deployments/100/stop"`,            // running -> stop
		`action="/sessions/deployments/100/restart"`,         // running -> restart
		`action="/sessions/deployments/200/start"`,           // stopped -> start
		`action="/sessions/deployments/211/start"`,           // crashed -> start
		`action="/sgc/100/backup/trigger"`,                   // back up now
		`name="backup_config_id" value="900"`,                // backup schedule
		`data-control="deploy"`,                              // deploy control
		`name="from" value="games-tree"`,                     // swap back into tree
		`hx-target="#games-workspace"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected control %q", want)
		}
	}
	if strings.Contains(body, `action="/sessions/deployments/200/stop"`) {
		t.Errorf("stopped deployment must not offer Stop")
	}
}

func TestGamesTree_NoGames(t *testing.T) {
	body := renderPage(t, GamesWorkspace(GamesTreeData{}))
	if !strings.Contains(body, "No games yet.") || !strings.Contains(body, `href="/games/new"`) {
		t.Errorf("expected empty-state with Add game, got: %s", body)
	}
}

func TestParseTreeSelection(t *testing.T) {
	cases := map[string]TreeSelection{
		"game:1":       {Kind: components.LevelGame, ID: 1},
		"config:2":     {Kind: components.LevelConfig, ID: 2},
		"deployment:3": {Kind: components.LevelDeployment, ID: 3},
		"":             {},
		"game:0":       {},
		"game:x":       {},
		"host:1":       {},
		"game":         {},
	}
	for in, want := range cases {
		if got := ParseTreeSelection(in); got != want {
			t.Errorf("ParseTreeSelection(%q) = %+v, want %+v", in, got, want)
		}
		if want.Key() != "" && ParseTreeSelection(want.Key()) != want {
			t.Errorf("Key round-trip failed for %+v", want)
		}
	}
}
