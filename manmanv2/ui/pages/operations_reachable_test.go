package pages

import (
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// TestPreM10OperationsReachable: every operation the pre-M10 UI offered has
// an enabled control on an M10 page.
func TestPreM10OperationsReachable(t *testing.T) {
	cases := []struct {
		op   string
		page templ.Component
		want string
	}{
		{"create game", GamesWorkspace(GamesTreeData{}), `href="/games/new"`},
		{"create config", treeFixtureComponent(TreeSelection{Kind: components.LevelGame, ID: 2}), `href="/games/2/configs/new"`},
		{"create config from game page", GamePage(gamePageFixture(true)), `/configs/new"`},
		{"deploy config to a host", treeFixtureComponent(TreeSelection{Kind: components.LevelConfig, ID: 21}), `action="/games/2/configs/21/deploy"`},
		{"start deployment", treeFixtureComponent(TreeSelection{Kind: components.LevelDeployment, ID: 200}), `/sessions/deployments/200/start"`},
		{"stop deployment", treeFixtureComponent(TreeSelection{Kind: components.LevelDeployment, ID: 210}), `/sessions/deployments/210/stop"`},
		{"restart deployment", treeFixtureComponent(TreeSelection{Kind: components.LevelDeployment, ID: 210}), `/sessions/deployments/210/restart"`},
		{"back up now from the tree", treeFixtureComponent(TreeSelection{Kind: components.LevelDeployment, ID: 100}), `/sgc/100/backup/trigger"`},
		{"back up now from the deployment page", DeploymentPage(deploymentWithBackupSchedule()), `/deployments/7/backup"`},
		{"edit and save deployment settings", DeploymentPage(deploymentPageFixture(DeploymentTabSettings)), `hx-post="/deployments/7/settings"`},
		{"add a port binding to the draft", DeploymentPage(deploymentPageFixture(DeploymentTabSettings)), `value="port-add"`},
		{"suggest a random free host port", DeploymentPage(deploymentPageFixture(DeploymentTabSettings)), `value="port-random:0"`},
		{"override deployment env", DeploymentPage(deploymentPageFixture(DeploymentTabSettings)), `value="env-override:BASE_ONLY"`},
		{"revert deployment env override", DeploymentPage(deploymentPageFixture(DeploymentTabSettings)), `value="env-revert:OVR_VAR"`},
		{"add a deployment env override", DeploymentPage(deploymentPageFixture(DeploymentTabSettings)), `value="env-add"`},
		{"run a game command on a live deployment", DeploymentPage(deploymentWithLiveCommand()), DeploymentRunCommandURL(7) + `"`},
		{"download a session's log", SessionDetail(sessionPageFixture("crashed", 137)), `/sessions/42/logs/download"`},
	}
	for _, tc := range cases {
		t.Run(tc.op, func(t *testing.T) {
			if body := renderPage(t, tc.page); !strings.Contains(body, tc.want) {
				t.Errorf("no control for %q: want %s in render", tc.op, tc.want)
			}
		})
	}
}

func deploymentWithBackupSchedule() DeploymentPageData {
	data := deploymentPageFixture(DeploymentTabSettings)
	data.Volumes[0].BackupConfigIDs = []int64{5}
	return data
}

// deploymentWithLiveCommand is the Overview tab with one runnable command.
func deploymentWithLiveCommand() DeploymentPageData {
	data := deploymentPageFixture(DeploymentTabOverview)
	data.Overview = DeploymentOverview{LiveSessionID: 42, Commands: []DeploymentCommand{{ActionID: 3, Label: "Save world"}}}
	return data
}
