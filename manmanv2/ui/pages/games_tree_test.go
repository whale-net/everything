package pages

import (
	"regexp"
	"strings"
	"testing"
	"time"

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
	for _, want := range []string{">1 crashed<", ">Crashed<", ">Running<", ">Stopped<"} {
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
			want:      []string{`href="/games/2/configs/21"`, "Open config page", `action="/games/2/configs/21/deploy"`, `action="/games/2/configs/21/duplicate"`, `data-child="deployment"`, ">zeta-box<"},
		},
		{
			name:      "deployment split",
			sel:       TreeSelection{Kind: components.LevelDeployment, ID: 211},
			ancestors: []string{"game", "config"},
			expanded:  "deployment",
			want:      []string{`href="/deployments/211"`, "Open deployment page", ">zeta-box<", `data-deployment-facts`},
		},
		{
			name:      "deployment paired",
			sel:       TreeSelection{Kind: components.LevelDeployment, ID: 100},
			ancestors: []string{"game", "config"},
			expanded:  "deployment",
			want:      []string{`data-paired="true"`, "Paired: only used by alpha-box", `href="/games/1/configs/10"`, "None. Edit the config directly."},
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
		`href="/games/new"`,                          // create game
		`href="/games/1/configs/new"`,                // create config
		`action="/sessions/deployments/100/stop"`,    // running -> stop
		`action="/sessions/deployments/100/restart"`, // running -> restart
		`action="/sessions/deployments/200/start"`,   // stopped -> start
		`action="/sessions/deployments/211/restart"`, // crashed -> restart
		`action="/sgc/100/backup/trigger"`,           // back up now
		`name="backup_config_id" value="900"`,        // backup schedule
		`data-control="deploy"`,                      // deploy control
		`name="from" value="games-tree"`,             // quick look swaps the workspace back
		`hx-target="#games-workspace"`,
		`name="from" value="games-tree-row"`, // tree rows refresh out of band
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected control %q", want)
		}
	}
	for _, notWant := range []string{`action="/sessions/deployments/200/stop"`, `action="/sessions/deployments/211/start"`} {
		if strings.Contains(body, notWant) {
			t.Errorf("unexpected control %q: each row offers only its one contextual action", notWant)
		}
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

func allDeploymentIDs(games []TreeGameRow) []int64 {
	var ids []int64
	for _, g := range games {
		for _, d := range g.Deployments() {
			ids = append(ids, d.ID())
		}
	}
	return ids
}

func TestParseGamesFilter(t *testing.T) {
	for in, want := range map[string]GamesFilter{
		"": GamesFilterAll, "running": GamesFilterRunning, "attention": GamesFilterAttention, "crashed": GamesFilterAll,
	} {
		if got := ParseGamesFilter(in); got != want {
			t.Errorf("ParseGamesFilter(%q) = %q, want %q", in, got, want)
		}
	}
	// The filter values must stay the ones the top-bar counts link to.
	if GamesFilterRunning.URL() != components.GamesTreeFilterURL(components.GamesFilterRunning) ||
		GamesFilterAttention.URL() != components.GamesTreeFilterURL(components.GamesFilterAttention) {
		t.Errorf("filter URLs drifted from the top-bar count links")
	}
}

func TestFilterGamesTree(t *testing.T) {
	all := treeFixture()
	if got := allDeploymentIDs(FilterGamesTree(all, GamesFilterAll)); len(got) != 4 {
		t.Errorf("All keeps every deployment, got %v", got)
	}

	running := FilterGamesTree(treeFixture(), GamesFilterRunning)
	if got := allDeploymentIDs(running); len(got) != 2 || got[0] != 210 || got[1] != 100 {
		t.Errorf("Running deployments = %v, want [210 100]", got)
	}
	for _, g := range running {
		for _, c := range g.Configs {
			if len(c.Deployments) == 0 {
				t.Errorf("Running kept config %s with nothing running", c.Config.GetName())
			}
		}
	}

	attention := FilterGamesTree(treeFixture(), GamesFilterAttention)
	if len(attention) != 1 || attention[0].Game.GetName() != "Valheim" || len(attention[0].Configs) != 1 {
		t.Fatalf("Needs attention should keep only Valheim/Hardcore, got %+v", attention)
	}
	hardcore := attention[0].Configs[0]
	if got := allDeploymentIDs(attention); len(got) != 1 || got[0] != 211 {
		t.Errorf("Needs attention deployments = %v, want [211]", got)
	}
	if hardcore.Paired {
		t.Errorf("Hardcore keeps its unpaired layout when filtered to one deployment")
	}

	if c := CountGamesTree(all); c.Running != 2 || c.Attention != 1 {
		t.Errorf("CountGamesTree = %+v, want 2 running, 1 attention", c)
	}
}

func TestGamesTree_FilterBar(t *testing.T) {
	games := treeFixture()
	body := renderPage(t, GamesWorkspace(GamesTreeData{
		Games:  FilterGamesTree(games, GamesFilterAttention),
		Filter: GamesFilterAttention,
		Counts: CountGamesTree(games),
	}))
	for _, want := range []string{
		`href="/games" class="btn btn-sm join-item" data-filter="all"`,
		`href="/games?filter=running" class="btn btn-sm join-item" data-filter="running"`,
		`href="/games?filter=attention" class="btn btn-sm join-item btn-active" data-filter="attention" aria-current="page"`,
		`<span class="badge badge-sm badge-soft badge-error">1</span>`,
		`data-legend`,
		`data-control="collapse-all"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in filter bar", want)
		}
	}
	if strings.Contains(body, `data-row="game" data-id="1"`) {
		t.Errorf("Ark has nothing needing attention and must be filtered out")
	}

	empty := renderPage(t, GamesWorkspace(GamesTreeData{Filter: GamesFilterAttention, TotalGames: 2}))
	if !strings.Contains(empty, "Nothing needs attention right now.") || !strings.Contains(empty, "Show all games") {
		t.Errorf("expected filtered empty state, got: %s", empty)
	}
	if strings.Contains(empty, "No games yet.") {
		t.Errorf("a filter with no matches is not an empty fleet")
	}
}

func TestDeploymentDetailText(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	row := func(status string, started, ended int64, exit int32) TreeDeploymentRow {
		s := &manmanpb.Session{Status: status, StartedAt: started, EndedAt: ended, ExitCode: exit}
		return TreeDeploymentRow{Latest: s, Status: status}
	}
	cases := map[string]struct {
		row  TreeDeploymentRow
		want string
	}{
		"crashed":        {row("crashed", 990_000, 1_000_000-12*60, 137), "exit 137, 12m ago"},
		"crashed no rc":  {row("crashed", 990_000, 1_000_000-60, 0), "1m ago"},
		"crashed no ts":  {row("crashed", 0, 0, 137), "exit 137"},
		"stopped no ts":  {row("stopped", 0, 0, 0), ""},
		"starting no ts": {row("starting", 0, 0, 0), ""},
		"stopped":        {row("stopped", 0, 1_000_000-3*86400, 0), "last ran 3d ago"},
		"starting":       {row("starting", 1_000_000-120, 0, 0), "started 2m ago"},
		"running":        {row("running", 1_000_000-3600, 0, 0), ""},
		"never":          {TreeDeploymentRow{Status: TreeStatusNeverStarted}, "Not started yet."},
	}
	for name, tc := range cases {
		if got := tc.row.DetailText(now); got != tc.want {
			t.Errorf("%s: DetailText = %q, want %q", name, got, tc.want)
		}
	}
}

func TestTreeDeploymentRow_RowAction(t *testing.T) {
	for status, want := range map[string]string{
		"running": TreeActionStop, "crashed": TreeActionRestart, "lost": TreeActionRestart,
		"stopped": TreeActionStart, "": TreeActionStart, "starting": "", "stopping": "",
	} {
		d := treeDep(1, 1, "box", status)
		if got := d.RowAction(); got != want {
			t.Errorf("RowAction(%q) = %q, want %q", status, got, want)
		}
	}
}

// deploymentRows splits the rendered tree into each deployment row's markup.
func deploymentRows(t *testing.T, body string) map[string]string {
	t.Helper()
	rows := map[string]string{}
	re := regexp.MustCompile(`<div id="tree-dep-(\d+)"`)
	locs := re.FindAllStringSubmatchIndex(body, -1)
	for i, loc := range locs {
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		rows[body[loc[2]:loc[3]]] = body[loc[0]:end]
	}
	return rows
}

func TestGamesTree_OneActionPerRowWithPendingIndicator(t *testing.T) {
	games := treeFixture()
	games[0].Configs[0].Deployments = append(games[0].Configs[0].Deployments, treeDep(212, 9, "mid-box", "starting"))
	body := renderPage(t, GamesTree(GamesTreeData{Games: games}))
	rows := deploymentRows(t, body)
	if len(rows) != 5 {
		t.Fatalf("expected 5 deployment rows, got %d", len(rows))
	}
	actionRe := regexp.MustCompile(`data-control="(start|stop|restart)"`)
	want := map[string]string{"100": "stop", "200": "start", "210": "stop", "211": "restart", "212": ""}
	for id, verb := range want {
		row := rows[id]
		got := actionRe.FindAllStringSubmatch(row, -1)
		if verb == "" {
			if len(got) != 0 {
				t.Errorf("row %s is mid-transition and must offer no action, got %v", id, got)
			}
			continue
		}
		if len(got) != 1 || got[0][1] != verb {
			t.Errorf("row %s actions = %v, want exactly [%s]", id, got, verb)
			continue
		}
		for _, w := range []string{
			`hx-post="/sessions/deployments/` + id + `/` + verb + `"`,
			`hx-swap="none"`,
			`hx-indicator="#tree-pending-` + id + `"`,
			`<span id="tree-pending-` + id + `" class="htmx-indicator`,
			`name="from" value="games-tree-row"`,
		} {
			if !strings.Contains(row, w) {
				t.Errorf("row %s: expected %q", id, w)
			}
		}
	}
	if !strings.Contains(rows["100"], `hx-confirm="Stop alpha-box?`) {
		t.Errorf("Stop must confirm first")
	}
	if strings.Contains(rows["211"], "hx-confirm") {
		t.Errorf("Restarting a crashed deployment needs no confirmation")
	}
}

func TestGamesTree_DetailLine(t *testing.T) {
	games := treeFixture()
	hardcore := &games[0].Configs[0]
	hardcore.Config.Image = "lloesche/valheim-server:latest"
	hardcore.Deployments[1].OverrideCount = 2 // 210 running, after sort
	hardcore.Deployments[1].Connect = components.BuildConnectAddressView("203.0.113.7", []*manmanpb.PortBinding{{HostPort: 2456, ContainerPort: 2456, Protocol: "UDP"}})
	hardcore.Deployments[0].Latest.ExitCode = 137
	hardcore.Deployments[0].Latest.EndedAt = time.Now().Add(-12 * time.Minute).Unix()
	games[0].Configs[1].Deployments[0].Latest.EndedAt = time.Now().Add(-72 * time.Hour).Unix() // Casual, stopped
	body := renderPage(t, GamesTree(GamesTreeData{Games: games}))
	rows := deploymentRows(t, body)

	running := rows["210"]
	for _, w := range []string{">2 overrides<", "203.0.113.7:2456", `title="Copy connect address"`} {
		if !strings.Contains(running, w) {
			t.Errorf("running row: expected %q", w)
		}
	}
	// The copy button sits outside the row's select link.
	link := regexp.MustCompile(`(?s)<a [^>]*data-tree-select.*?</a>`).FindString(running)
	if strings.Contains(link, "<button") || strings.Contains(link, "203.0.113.7") {
		t.Errorf("connect address and copy must be outside the select link, got link: %s", link)
	}
	if !strings.Contains(rows["211"], "exit 137, 12m ago") {
		t.Errorf("crashed row: expected crash summary, got: %s", rows["211"])
	}
	if !strings.Contains(rows["200"], "last ran 3d ago") {
		t.Errorf("stopped row: expected last ran")
	}
	if strings.Contains(rows["200"], "Copy connect address") {
		t.Errorf("stopped row shows no connect address")
	}
	if !strings.Contains(body, `>1 deployment overrides<`) || !strings.Contains(body, `<span class="font-mono">lloesche/valheim-server:latest</span>`) {
		t.Errorf("config row: expected override rollup and image")
	}

	empty := regexp.MustCompile(`(?s)data-row="config" data-id="22".*?</a>`).FindString(body)
	if !strings.Contains(empty, "border-dashed") {
		t.Errorf("never-deployed config row must be dashed, got: %s", empty)
	}
	if strings.Contains(rows["210"], "border-dashed") {
		t.Errorf("deployed rows are not dashed")
	}
}

func TestGamesTreeLive_OutOfBandRows(t *testing.T) {
	games := treeFixture()
	sel := TreeSelection{Kind: components.LevelDeployment, ID: 211}
	body := renderPage(t, GamesTreeLive(GamesTreeData{Games: games, Selection: sel, Counts: CountGamesTree(games)}))
	for _, id := range []string{"tree-dep-100", "tree-dep-200", "tree-dep-210", "tree-dep-211", "tree-rollup-game-1", "tree-rollup-game-2", "tree-attention-count", "games-tree-live"} {
		if !regexp.MustCompile(`id="` + id + `"[^>]*hx-swap-oob="true"`).MatchString(body) {
			t.Errorf("expected %s out of band", id)
		}
	}
	if n := strings.Count(body, `aria-current="page"`); n != 1 || !strings.Contains(deploymentRows(t, body)["211"], `aria-current="page"`) {
		t.Errorf("the refresh keeps exactly the selected row current, got %d", n)
	}
	if !strings.Contains(body, `hx-trigger="every 15s"`) {
		t.Errorf("a settled tree polls slowly")
	}
	if strings.Contains(body, "tree-rollup-config-") {
		t.Errorf("config rows carry no rollup badge to refresh")
	}

	games[1].Configs[0].Deployments[0] = treeDep(100, 7, "alpha-box", "stopping")
	body = renderPage(t, GamesTreeLive(GamesTreeData{Games: games, Filter: GamesFilterRunning}))
	if !strings.Contains(body, `hx-trigger="every 3s"`) || !strings.Contains(body, `hx-get="/games?filter=running&amp;live=1"`) {
		t.Errorf("a mid-transition tree polls fast and keeps its filter, got: %s", body)
	}
}

func TestGameCollapsed(t *testing.T) {
	stopped := TreeGameRow{Game: &manmanpb.Game{GameId: 5}, Configs: []TreeConfigRow{{
		Config:      &manmanpb.GameConfig{ConfigId: 51},
		Deployments: []TreeDeploymentRow{treeDep(501, 1, "box", "stopped")},
	}}}
	if !GameCollapsed(stopped, TreeSelection{}) {
		t.Errorf("an all-stopped game starts collapsed")
	}
	if GameCollapsed(stopped, TreeSelection{Kind: components.LevelDeployment, ID: 501}) {
		t.Errorf("a game holding the selection stays open")
	}
	stopped.Configs = append(stopped.Configs, TreeConfigRow{Config: &manmanpb.GameConfig{ConfigId: 52}})
	if GameCollapsed(stopped, TreeSelection{}) {
		t.Errorf("a game with a never-deployed config stays open")
	}
	if GameCollapsed(treeFixture()[0], TreeSelection{}) {
		t.Errorf("a game with running deployments stays open")
	}
}

// rowClass returns the class of the tree row whose select link has key sel.
func rowClass(t *testing.T, body, sel string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)<div data-tree-row[^>]*class="([^"]*)"[^>]*>\s*(?:<button[^>]*>\s*<span[^>]*>▾</span>\s*</button>\s*)?<a [^>]*data-sel="` + regexp.QuoteMeta(sel) + `"`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no row for %s", sel)
	}
	return m[1]
}

func TestGamesTree_AttentionBorderAndAncestorShading(t *testing.T) {
	body := renderPage(t, GamesTree(GamesTreeData{Games: treeFixture(), Selection: TreeSelection{Kind: components.LevelDeployment, ID: 210}}))
	if c := rowClass(t, body, "game:2"); !strings.Contains(c, "border-error/40") || !strings.Contains(c, "bg-base-200") {
		t.Errorf("Valheim needs attention and holds the selection: %q", c)
	}
	if c := rowClass(t, body, "config:21"); !strings.Contains(c, "bg-base-200") || strings.Contains(c, "border-error") {
		t.Errorf("Hardcore is an ancestor of the selection: %q", c)
	}
	if c := rowClass(t, body, "deployment:210"); !strings.Contains(c, "border-primary bg-primary/10") {
		t.Errorf("selected row highlight: %q", c)
	}
	if c := rowClass(t, body, "game:1"); !strings.Contains(c, "border-base-300 bg-base-100") {
		t.Errorf("Ark is neither: %q", c)
	}
	if strings.Contains(body, `id="tree-rollup-config-`) {
		t.Errorf("config rows show no rollup badge")
	}
}

func TestSortGamesTree_ConfigsByCreation(t *testing.T) {
	games := []TreeGameRow{{Game: &manmanpb.Game{GameId: 1}, Configs: []TreeConfigRow{
		{Config: &manmanpb.GameConfig{ConfigId: 12, Name: "modded-plus"}, Deployments: []TreeDeploymentRow{treeDep(1, 1, "a", "running")}},
		{Config: &manmanpb.GameConfig{ConfigId: 11, Name: "vanilla"}, Deployments: []TreeDeploymentRow{treeDep(2, 1, "a", "running")}},
	}}}
	SortGamesTree(games)
	if got := games[0].Configs[0].Config.GetName(); got != "vanilla" {
		t.Errorf("configs[0] = %q, want vanilla (created first)", got)
	}
}

func TestQuickLook_NestsAncestorsWithGuideLinesAndClose(t *testing.T) {
	body := renderPage(t, QuickLookPane(ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelDeployment, ID: 211})))
	if n := strings.Count(body, "border-l border-base-300"); n != 2 {
		t.Errorf("deployment under a split config nests 2 guide lines, got %d", n)
	}
	if !strings.Contains(body, `aria-label="Close quick look"`) || !strings.Contains(body, `hx-get="/games?pane=1"`) {
		t.Errorf("expected a close control that clears the selection, got: %s", body)
	}
	game := strings.Index(body, `data-ancestor="game"`)
	config := strings.Index(body, `data-ancestor="config"`)
	dep := strings.Index(body, `data-expanded="deployment"`)
	if !(game >= 0 && game < config && config < dep) {
		t.Errorf("expected game, then config, then the deployment; got %d, %d, %d", game, config, dep)
	}
}

func TestQuickLook_PaneLinksKeepFilter(t *testing.T) {
	q := ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelDeployment, ID: 211})
	q.Filter = GamesFilterAttention
	body := renderPage(t, QuickLookPane(q))
	for _, want := range []string{
		`hx-push-url="/games?filter=attention&amp;sel=config%3A21"`,
		`hx-get="/games?filter=attention&amp;sel=game%3A2&amp;pane=1"`,
		`hx-push-url="/games?filter=attention"`, // close
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q, got: %s", want, body)
		}
	}
}

func TestQuickLook_NothingSelectedShowsFleetTiles(t *testing.T) {
	q := ResolveQuickLook(treeFixture(), TreeSelection{})
	q.Fleet = QuickLookFleet{Running: 3, Attention: 1, ServersOnline: 4, ServersTotal: 5}
	body := renderPage(t, QuickLookPane(q))
	for _, want := range []string{`data-quick-look="fleet"`, ">Running<", `stat-value text-success">3<`, `stat-value text-error">1<`, ">4 of 5<", "border-dashed"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in empty pane, got: %s", want, body)
		}
	}
}

func TestQuickLook_GameLevelRollupsEnvAndLibraries(t *testing.T) {
	q := ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelGame, ID: 2})
	q.Detail.Game = QuickLookGameDetail{DefaultEnvCount: 2, CommandCount: 3, LibraryCount: 4}
	body := renderPage(t, QuickLookPane(q))
	for _, want := range []string{
		"1 of 3 deployments", "2 variables", "Game default", "3 actions, shared by every config", "4 in Workshop",
		`data-child="config"`, ">1 crashed<", ">1 running<", ">Not deployed<",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in game pane, got: %s", want, body)
		}
	}
}

func TestQuickLook_ConfigLevelDetail(t *testing.T) {
	q := ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelConfig, ID: 21})
	q.Detail.Config = QuickLookConfigDetail{
		Args:           "-world Midgard",
		ContainerPorts: "2456-2458/udp",
		EnvCount:       6,
		Volumes:        []QuickLookVolume{{Name: "world", BackupEveryMinutes: 60}, {Name: "config"}},
		GameCommands:   2, OwnCommands: 1, HiddenCommands: 1,
		Libraries:    []QuickLookLibrary{{ID: 7, Name: "QoL Plugins", AddonCount: 7}},
		OverrideKeys: map[int64][]string{210: {"SERVER_PUBLIC"}},
	}
	body := renderPage(t, QuickLookPane(q))
	for _, want := range []string{
		"-world Midgard", "2456-2458/udp", "6 variables", "2 volumes", "world backed up every 60m",
		"3 actions", "2 from game, 1 own, 1 hidden", "QoL Plugins", "7 addons",
		"Changes here reach both deployments on their next start. alpha-box keeps its overrides for SERVER_PUBLIC.",
		`data-control="duplicate"`, `data-deploy-form`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in config pane, got: %s", want, body)
		}
	}
}

func TestQuickLook_DeploymentLevelDetail(t *testing.T) {
	q := ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelDeployment, ID: 210})
	q.Now = time.Unix(10_000, 0)
	q.Deployment.Latest.StartedAt = 10_000 - 3*3600 - 12*60
	q.Detail.Deployment = QuickLookDeploymentDetail{
		Password:      "hunter2",
		LiveSessionID: 2100,
		Console:       []DeploymentConsoleLine{{Time: "17:13", Message: "New connection", Level: "info"}},
		LastBackup:    &DeploymentBackupRow{BackupID: 9, Status: "failed", At: time.Unix(10_000-14*60, 0)},
		Commands:      []DeploymentCommand{{ActionID: 1, Label: "Save world", Source: components.SourceGameDefault}},
		Differs:       []QuickLookDiff{{Label: "SERVER_PUBLIC", Value: "true", Source: components.SourceDeploymentOverride}},
	}
	body := renderPage(t, QuickLookPane(q))
	for _, want := range []string{
		"data-password", "hunter2", ">Reveal<",
		"3h 12m (session started",
		">Failed<", ">14m ago<",
		"data-pane-console", "New connection", ">Live<",
		"data-pane-commands", "Save world", `action="/sgc/210/actions/run"`,
		"data-differs", "SERVER_PUBLIC", "Deployment override",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in deployment pane, got: %s", want, body)
		}
	}
}

func TestQuickLook_CrashedDeploymentOffersOnlyRestart(t *testing.T) {
	q := ResolveQuickLook(treeFixture(), TreeSelection{Kind: components.LevelDeployment, ID: 211})
	q.Deployment.Latest.ExitCode = 137
	q.Deployment.Latest.StartedAt = 1000
	q.Deployment.Latest.EndedAt = 1000 + 2*3600 + 4*60
	body := renderPage(t, QuickLookPane(q))
	if !strings.Contains(body, "Exited with code 137 (killed, out of memory) after 2h 4m.") {
		t.Errorf("expected crash summary, got: %s", body)
	}
	if !strings.Contains(body, `action="/sessions/deployments/211/restart"`) || strings.Contains(body, `action="/sessions/deployments/211/start"`) {
		t.Errorf("a crashed deployment offers Restart only, got: %s", body)
	}
	if !strings.Contains(body, "Server isn't running. Restart it to send commands.") {
		t.Errorf("expected the not-running commands hint")
	}
}

func TestQuickLookHelpers(t *testing.T) {
	if got := GamesTreeSelURL("config:2", GamesFilterRunning); got != "/games?filter=running&sel=config%3A2" {
		t.Errorf("GamesTreeSelURL = %q", got)
	}
	if got := GamesTreeSelURL("", GamesFilterAll); got != "/games" {
		t.Errorf("GamesTreeSelURL empty = %q", got)
	}
	for in, want := range map[int32]string{30: "30m", 60: "60m", 90: "90m", 120: "2h", 1440: "24h"} {
		if got := cadenceLabel(in); got != want {
			t.Errorf("cadenceLabel(%d) = %q, want %q", in, got, want)
		}
	}
	if got := ShortImage("lloesche/valheim-server:latest"); got != "valheim-server:latest" {
		t.Errorf("ShortImage = %q", got)
	}
	games := treeFixture()
	hardcore := games[0].Configs[0]
	if got := ConfigPaneBadge(hardcore).Label; got != "1 crashed" {
		t.Errorf("crashed config badge = %q, want 1 crashed", got)
	}
	healthy := TreeConfigRow{Deployments: []TreeDeploymentRow{treeDep(1, 1, "a", "running"), treeDep(2, 2, "b", "stopped")}}
	if got := ConfigPaneBadge(healthy).Label; got != "1 of 2 running" {
		t.Errorf("healthy config badge = %q, want 1 of 2 running", got)
	}
	var labels []string
	for _, r := range StatusCounts(healthy.Deployments) {
		labels = append(labels, r.Label)
	}
	if strings.Join(labels, ",") != "1 running,1 stopped" {
		t.Errorf("StatusCounts = %v", labels)
	}
	three := TreeConfigRow{Deployments: []TreeDeploymentRow{treeDep(1, 1, "a", "running"), treeDep(2, 2, "b", "stopped"), treeDep(3, 3, "c", "stopped")}}
	three.Deployments[2].OverrideCount = 2
	if got := BlastRadius(three, nil); got != "Changes here reach all 3 deployments on their next start. c keeps its 2 overrides." {
		t.Errorf("BlastRadius = %q", got)
	}
	if got := BlastRadius(TreeConfigRow{}, nil); got != "" {
		t.Errorf("BlastRadius with no deployment = %q, want empty", got)
	}
	now := time.Date(2026, 12, 14, 17, 14, 0, 0, time.Local)
	s := &manmanpb.Session{Status: "running", StartedAt: now.Add(-(3*time.Hour + 12*time.Minute)).Unix()}
	if got := UpForLabel(s, now); got != "3h 12m (session started 14:02)" {
		t.Errorf("UpForLabel = %q", got)
	}
	if got := UpForLabel(&manmanpb.Session{Status: "stopped", StartedAt: 1}, now); got != "" {
		t.Errorf("UpForLabel for a stopped session = %q, want empty", got)
	}
}
