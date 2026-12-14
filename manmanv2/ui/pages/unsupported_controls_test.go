package pages

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"golang.org/x/net/html"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// unsupportedLabels are deferred operations: any control whose visible text
// contains one of these words must be a disabled UnsupportedControl.
var unsupportedLabels = []string{"restore", "wipe", "copy", "download", "history", "browse", "data left"}

// unsupportedFixture is one rendered page or page state scanned for enabled
// deferred-operation controls.
type unsupportedFixture struct {
	name      string
	component func() templ.Component
}

// supportedControlExceptions are supported controls whose label happens to
// contain a deferred-operation word.
var supportedControlExceptions = []string{
	"copy connect address", // clipboard copy of a deployment's join address
}

// supportedControlAttrs mark supported controls whose label names a
// deferred operation.
var supportedControlAttrs = []string{
	"data-backup-download", // a completed backup run's snapshot download
	"data-copy",            // clipboard copy of a value shown beside it
	"data-log-download",    // a session's whole log as a text file
}

// unsupportedFixtures lists every M10 page and state the scan covers.
var unsupportedFixtures = []unsupportedFixture{
	{"games tree", func() templ.Component { return treeFixtureComponent(TreeSelection{}) }},
	{"games tree empty", func() templ.Component { return GamesWorkspace(GamesTreeData{}) }},
	{"games tree game quick look", func() templ.Component {
		return treeFixtureComponent(TreeSelection{Kind: components.LevelGame, ID: 2})
	}},
	{"games tree config quick look", func() templ.Component {
		return treeFixtureComponent(TreeSelection{Kind: components.LevelConfig, ID: 21})
	}},
	{"games tree deployment quick look", func() templ.Component {
		return treeFixtureComponent(TreeSelection{Kind: components.LevelDeployment, ID: 210})
	}},
	{"game page admin", func() templ.Component { return GamePage(gamePageFixture(true)) }},
	{"game page viewer", func() templ.Component { return GamePage(gamePageFixture(false)) }},
	{"config page admin", func() templ.Component { return ConfigPage(configPageFixture(true)) }},
	{"config page viewer", func() templ.Component { return ConfigPage(configPageFixture(false)) }},
	{"deployment settings tab", func() templ.Component { return DeploymentPage(deploymentPageFixture(DeploymentTabSettings)) }},
	{"deployment settings tab with backup schedule", func() templ.Component { return DeploymentPage(deploymentWithBackupSchedule()) }},
	{"deployment sessions tab", func() templ.Component { return DeploymentPage(deploymentPageFixture(DeploymentTabSessions)) }},
	{"activity", func() templ.Component {
		return Activity(components.LayoutData{Title: "Activity"}, activityFixtureData())
	}},
	{"session running", func() templ.Component { return SessionDetail(sessionPageFixture("running", 0)) }},
	{"session crashed", func() templ.Component { return SessionDetail(sessionPageFixture("crashed", 137)) }},
	{"servers list", func() templ.Component { return Servers(serversFixture(false)) }},
	{"servers manage pane", func() templ.Component { return Servers(serversFixture(true)) }},
	{"backups runs", func() templ.Component { return BackupsWorkspacePage(backupsWorkspaceFixture()) }},
	{"backups run detail", func() templ.Component {
		data := backupsWorkspaceFixture()
		data.Selected = &BackupRunDetailData{
			Backup:               &manmanpb.Backup{BackupId: 1, Status: "completed", TriggerSource: "manual"},
			ServerGameConfigName: "Alpha",
			VolumeName:           "World",
		}
		return BackupsWorkspacePage(data)
	}},
	{"backups completed run detail", func() templ.Component {
		data := backupsWorkspaceFixture()
		data.Selected = &BackupRunDetailData{
			Backup: &manmanpb.Backup{BackupId: 1, Status: "completed", S3Url: "s3://b/run-1.tar.gz"},
		}
		return BackupsWorkspacePage(data)
	}},
	{"backups schedules", func() templ.Component {
		data := backupsWorkspaceFixture()
		data.Tab = BackupsTabSchedules
		return BackupsWorkspacePage(data)
	}},
	{"workshop libraries", func() templ.Component {
		return WorkshopWorkspacePage(WorkshopWorkspaceData{Tab: WorkshopTabLibraries})
	}},
	{"workshop installs", func() templ.Component { return WorkshopWorkspacePage(workshopInstallsFixture()) }},
	{"workshop cache", func() templ.Component {
		return WorkshopWorkspacePage(WorkshopWorkspaceData{Tab: WorkshopTabCache})
	}},
	{"connect address", func() templ.Component {
		return components.ConnectAddressDisplay(components.ConnectAddressView{
			Addresses: []components.ConnectAddress{{Address: "203.0.113.5:2456", Port: 2456, Protocol: "UDP"}},
		})
	}},
	{"deployment header with password", func() templ.Component {
		return components.DeploymentHeader(components.DeploymentHeaderData{
			SGCID: 1, Name: "vanilla on host-01", Latest: &manmanpb.Session{Status: "running"}, Password: "pw",
			Connect: components.ConnectAddressView{Addresses: []components.ConnectAddress{{Address: "203.0.113.5:2456", Protocol: "UDP"}}},
		})
	}},
	{"deployment rail", func() templ.Component {
		return components.DeploymentRail(components.DeploymentRailData{
			Status: "running", Links: components.DeploymentQuickLinks(1, 2, 3, 4),
			LastBackup: &components.RailBackup{Status: "completed", URL: components.BackupsURL()},
		})
	}},
}

func treeFixtureComponent(sel TreeSelection) templ.Component {
	games := treeFixture()
	q := ResolveQuickLook(games, sel)
	q.Servers = []*manmanpb.Server{{ServerId: 7, Name: "alpha-box"}}
	return GamesWorkspace(GamesTreeData{Games: games, Selection: sel, QuickLook: q})
}

func serversFixture(selected bool) ServersPageData {
	host := &InfrastructureHost{Server: &manmanpb.Server{ServerId: 9, Name: "h9", Status: "online"}}
	data := ServersPageData{
		Workspace: components.WorkspaceData{Active: components.SectionServers},
		Hosts:     []*InfrastructureHost{host},
	}
	if selected {
		data.Selected = host
	}
	return data
}

// enabledUnsupportedControls returns the text of every enabled button, link
// or hx-* trigger in doc whose text names a deferred operation.
func enabledUnsupportedControls(doc string) ([]string, error) {
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		return nil, err
	}
	var hits []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && isActionable(n) && !isDisabled(n) && !isSupportedControl(n) {
			if text := strings.ToLower(strings.Join(strings.Fields(controlLabel(n)), " ")); namesDeferredOp(text) {
				hits = append(hits, text)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return hits, nil
}

// controlLabel is a control's visible text plus its title and aria-label,
// so icon-only controls are scanned too.
func controlLabel(n *html.Node) string {
	label := nodeText(n)
	for _, a := range n.Attr {
		if a.Key == "title" || a.Key == "aria-label" {
			label += " " + a.Val
		}
	}
	return label
}

// namesDeferredOp reports whether a control label names a deferred
// operation and is not an allowed supported control.
func namesDeferredOp(text string) bool {
	for _, e := range supportedControlExceptions {
		if strings.Contains(text, e) {
			return false
		}
	}
	for _, label := range unsupportedLabels {
		if strings.Contains(text, label) {
			return true
		}
	}
	return false
}

func isActionable(n *html.Node) bool {
	switch n.Data {
	case "button":
		return true
	case "a":
		return hasAttr(n, "href")
	case "input":
		for _, a := range n.Attr {
			if a.Key == "type" && (a.Val == "submit" || a.Val == "button") {
				return true
			}
		}
	}
	// An hx request element is a control only when a click fires it; a
	// region polling or reloading on an event is not.
	hasRequest, trigger := false, ""
	for _, a := range n.Attr {
		switch a.Key {
		case "hx-get", "hx-post", "hx-put", "hx-patch", "hx-delete":
			hasRequest = true
		case "hx-trigger":
			trigger = a.Val
		}
	}
	return hasRequest && (trigger == "" || strings.Contains(trigger, "click"))
}

func isSupportedControl(n *html.Node) bool {
	for _, a := range supportedControlAttrs {
		if hasAttr(n, a) {
			return true
		}
	}
	return false
}

func isDisabled(n *html.Node) bool {
	if hasAttr(n, "disabled") {
		return true
	}
	for _, a := range n.Attr {
		if a.Key == "aria-disabled" && a.Val == "true" {
			return true
		}
	}
	return false
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteString(" ")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func renderUnsupportedFixture(t *testing.T, c templ.Component) string {
	t.Helper()
	var buf bytes.Buffer
	if err := c.Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

func TestEnabledUnsupportedControls_Scanner(t *testing.T) {
	ok := renderUnsupportedFixture(t, components.UnsupportedControl("Restore"))
	if hits, err := enabledUnsupportedControls(ok); err != nil || len(hits) != 0 {
		t.Errorf("UnsupportedControl flagged: %v %v", hits, err)
	}
	bad := `<div><button hx-post="/x">Restore backup</button><a href="/d">Download</a><button>Start</button></div>`
	hits, err := enabledUnsupportedControls(bad)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Errorf("want 2 enabled unsupported controls, got %v", hits)
	}
	if hits, _ := enabledUnsupportedControls(`<a href="/backups/runs/1/download" data-backup-download>Download</a>`); len(hits) != 0 {
		t.Errorf("backup run download is supported, got %v", hits)
	}

	// Icon-only controls are caught by title; the connect-address copy is
	// the one explicit exception.
	icons := `<div><button title="Copy from another deployment">+</button><button title="Copy connect address">c</button></div>`
	hits, err = enabledUnsupportedControls(icons)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0], "another deployment") {
		t.Errorf("want only the deployment-copy control flagged, got %v", hits)
	}
}

func TestNoEnabledUnsupportedControls(t *testing.T) {
	for _, f := range unsupportedFixtures {
		t.Run(f.name, func(t *testing.T) {
			hits, err := enabledUnsupportedControls(renderUnsupportedFixture(t, f.component()))
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range hits {
				t.Errorf("enabled control for unsupported operation: %q", h)
			}
		})
	}
}
