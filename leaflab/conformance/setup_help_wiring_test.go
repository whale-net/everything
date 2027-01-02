// Package conformance holds structural conformance tests for LeafLab's
// cross-domain local-dev wiring and operator docs. Tests read the real
// checked-in Tiltfiles, agent definition and docs as data so drift between
// them is caught directly.
package conformance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	for _, c := range []string{".", "..", "../..", "../../..", "../../../.."} {
		leaflabMarker := filepath.Join(c, "leaflab", "BUILD.bazel")
		whagentMarker := filepath.Join(c, "whagent_net", "BUILD.bazel")
		lf, lerr := os.Stat(leaflabMarker)
		wf, werr := os.Stat(whagentMarker)
		if lerr == nil && !lf.IsDir() && werr == nil && !wf.IsDir() {
			return c
		}
	}
	t.Fatal("could not locate leaflab/BUILD.bazel and whagent_net/BUILD.bazel -- check the data dependencies in BUILD.bazel")
	return ""
}

func mustRead(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatalf("read %s: %v (check the data dependencies in BUILD.bazel)", rel, err)
	}
	return string(b)
}

func assertContains(t *testing.T, name, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("%s must contain %q", name, needle)
	}
}

func assertEnvWired(t *testing.T, name, file, envVar, placeholder string) {
	t.Helper()
	re := regexp.MustCompile(`(?m)- name: ` + regexp.QuoteMeta(envVar) + `\s*\n\s*value: "\{` + regexp.QuoteMeta(placeholder) + `\}"`)
	if !re.MatchString(file) {
		t.Errorf("%s does not wire %s from {%s}", name, envVar, placeholder)
	}
}

// TestSetupHelpTiltfilesShareIdentifiers proves the local Tiltfiles agree on
// every string that has to match byte-for-byte across services and the agent
// definition: the two issuer values, the claim audience/server_url and the
// service-account client id on the on-behalf-of allowlist.
func TestSetupHelpTiltfilesShareIdentifiers(t *testing.T) {
	leaflabTF := mustRead(t, "leaflab/Tiltfile")
	whagentTF := mustRead(t, "whagent_net/Tiltfile")
	agentsYAML := mustRead(t, "whagent_net/config/agents.yaml")

	// whagent-net claim issuer (WHAGENT_ISSUER) and Keycloak/OIDC issuer must
	// have the same local defaults in both Tiltfiles.
	const whagentIssuerDefault = "os.environ.get('WHAGENT_ISSUER', 'whagent-net')"
	assertContains(t, "leaflab/Tiltfile", leaflabTF, whagentIssuerDefault)
	assertContains(t, "whagent_net/Tiltfile", whagentTF, whagentIssuerDefault)

	const oidcIssuerDefault = "os.environ.get('WHAGENT_OIDC_ISSUER', 'dev-issuer')"
	assertContains(t, "leaflab/Tiltfile", leaflabTF, oidcIssuerDefault)
	assertContains(t, "whagent_net/Tiltfile", whagentTF, oidcIssuerDefault)

	// Both Tiltfiles default the setup-help service-account client id to the
	// same value, and whagent-net's allowlist defaults to that client id alone.
	const clientIDDefault = "leaflab_setup_help_client_id = os.environ.get('LEAFLAB_SETUP_HELP_CLIENT_ID', 'leaflab-ui-local')"
	assertContains(t, "leaflab/Tiltfile", leaflabTF, clientIDDefault)
	assertContains(t, "whagent_net/Tiltfile", whagentTF, clientIDDefault)

	allowlistRe := regexp.MustCompile(`(?s)whagent_on_behalf_of_allowed_client_ids = os\.environ\.get\(\s*'WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS',\s*leaflab_setup_help_client_id,\s*\)`)
	if !allowlistRe.MatchString(whagentTF) {
		t.Errorf("whagent_net/Tiltfile must default WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS to leaflab_setup_help_client_id")
	}

	// leaflab-mcp's claim audience default equals the setup-help agent's
	// server_url verbatim (trailing slash included).
	audienceRe := regexp.MustCompile(`(?s)'LEAFLAB_MCP_WHAGENT_AUDIENCE',\s*'([^']+)'`)
	audMatch := audienceRe.FindStringSubmatch(leaflabTF)
	if len(audMatch) != 2 {
		t.Fatalf("leaflab/Tiltfile must default LEAFLAB_MCP_WHAGENT_AUDIENCE to a literal URL")
	}
	claimURL := audMatch[1]

	agentBlockRe := regexp.MustCompile(`(?ms)^  - agent_id: leaflab-setup-help\n(.*?)(?:\n  - agent_id:|\z)`)
	agentBlockMatch := agentBlockRe.FindStringSubmatch(agentsYAML)
	if len(agentBlockMatch) != 2 {
		t.Fatalf("whagent_net/config/agents.yaml must define agent_id leaflab-setup-help")
	}
	agentBlock := agentBlockMatch[1]

	serverURLRe := regexp.MustCompile(`server_url: "([^"]+)"`)
	serverMatch := serverURLRe.FindStringSubmatch(agentBlock)
	if len(serverMatch) != 2 {
		t.Fatalf("leaflab-setup-help agent definition must have a server_url")
	}
	if serverMatch[1] != claimURL {
		t.Errorf("agent server_url = %q, want leaflab-mcp LEAFLAB_MCP_WHAGENT_AUDIENCE default %q", serverMatch[1], claimURL)
	}
	if claimURL != "http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/" {
		t.Errorf("unexpected local leaflab-mcp claim audience %q", claimURL)
	}

	assertContains(t, "leaflab-setup-help definition", agentBlock, "required_role: whagent-leaflab-setup-help")
	assertContains(t, "leaflab-setup-help definition", agentBlock, "private_sessions: true")
	for _, tool := range []string{
		"plan_mux_wiring", "get_board_configuration", "propose_board_change", "get_board_change_status",
	} {
		assertContains(t, "leaflab-setup-help allowed_tools", agentBlock, "- "+tool+"\n")
	}
	for _, directWrite := range []string{
		"add_sensor_chip", "rewire_chip", "rename_board", "rename_sensor", "retire_sensor", "place_sensor",
	} {
		if strings.Contains(agentBlock, "- "+directWrite+"\n") {
			t.Errorf("leaflab-setup-help allowed_tools must not offer direct write tool %q", directWrite)
		}
	}
}

// TestLeaflabMCPTiltAuthModeForwardsClaims proves the local leaflab-mcp
// deployment forwards verified whagent claims to leaflab-api.
func TestLeaflabMCPTiltAuthModeForwardsClaims(t *testing.T) {
	leaflabTF := mustRead(t, "leaflab/Tiltfile")
	blockRe := regexp.MustCompile(`(?s)name: leaflab-mcp\n.*?(?:\n---|\z)`)
	block := blockRe.FindString(leaflabTF)
	if block == "" {
		t.Fatal("leaflab/Tiltfile must define the leaflab-mcp deployment")
	}
	authModeRe := regexp.MustCompile(`- name: GRPC_AUTH_MODE\s*\n\s*value: "([^"]+)"`)
	match := authModeRe.FindStringSubmatch(block)
	if len(match) != 2 {
		t.Fatal("leaflab-mcp deployment must set GRPC_AUTH_MODE")
	}
	if match[1] != "oidc" {
		t.Errorf("leaflab-mcp GRPC_AUTH_MODE = %q, want oidc so the claim is forwarded", match[1])
	}
}

// TestLeaflabAPITiltNoneModeDeclaresDevWebClient proves the local leaflab-api
// deployment keeps GRPC_AUTH_MODE=none and declares one consistent dev web
// login client for support access: the write allowlist, the web login client
// and the dev knob are all wired from the same default.
func TestLeaflabAPITiltNoneModeDeclaresDevWebClient(t *testing.T) {
	leaflabTF := mustRead(t, "leaflab/Tiltfile")
	blockRe := regexp.MustCompile(`(?s)name: leaflab-api\n.*?(?:\n---|\z)`)
	block := blockRe.FindString(leaflabTF)
	if block == "" {
		t.Fatal("leaflab/Tiltfile must define the leaflab-api deployment")
	}

	authModeRe := regexp.MustCompile(`- name: GRPC_AUTH_MODE\s*\n\s*value: "([^"]+)"`)
	if match := authModeRe.FindStringSubmatch(block); len(match) == 2 && match[1] != "none" {
		t.Errorf("leaflab-api GRPC_AUTH_MODE = %q, want none (or unset, defaulting to none)", match[1])
	}
	for _, env := range []string{"GRPC_WRITE_CLIENT_IDS", "GRPC_WEB_CLIENT_ID", "LEAFLAB_DEV_WEB_CLIENT_ID"} {
		assertEnvWired(t, "leaflab/Tiltfile", block, env, "leaflab_dev_web_client_id")
	}
	assertContains(t, "leaflab/Tiltfile", leaflabTF,
		"leaflab_dev_web_client_id = os.environ.get('LEAFLAB_DEV_WEB_CLIENT_ID', 'leaflab-ui-local')")
	assertContains(t, "leaflab/Tiltfile format()", leaflabTF, "leaflab_dev_web_client_id=leaflab_dev_web_client_id")
}

// TestSetupHelpTiltDeploymentsWireEnv proves each local Tilt deployment gets
// its half of the setup-help chain, fed from the shared top-level values.
func TestSetupHelpTiltDeploymentsWireEnv(t *testing.T) {
	leaflabTF := mustRead(t, "leaflab/Tiltfile")
	whagentTF := mustRead(t, "whagent_net/Tiltfile")

	// leaflab-ui -> whagent-net api (delegated start).
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_SETUP_HELP_ENABLED", "setup_help_enabled")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_SETUP_HELP_WHAGENT_ADDRESS", "setup_help_whagent_address")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_SETUP_HELP_AGENT_ID", "setup_help_agent_id")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_SETUP_HELP_CLIENT_ID", "setup_help_client_id")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_SETUP_HELP_CLIENT_SECRET", "setup_help_client_secret")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_SETUP_HELP_TOKEN_URL", "setup_help_token_url")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "OIDC_ISSUER", "leaflab_oidc_issuer")

	// leaflab-mcp claim verification.
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_MCP_WHAGENT_JWKS_URL", "whagent_jwks_url")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_MCP_WHAGENT_ISSUER", "whagent_issuer")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_MCP_WHAGENT_AUDIENCE", "leaflab_mcp_claim_url")

	// leaflab-api claim verification.
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "GRPC_OIDC_ISSUER", "leaflab_oidc_issuer")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_API_WHAGENT_JWKS_URL", "whagent_jwks_url")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_API_WHAGENT_ISSUER", "whagent_issuer")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE", "leaflab_mcp_claim_url")

	// Approval-gated setup-agent change flags (local Tilt only defaults on).
	assertContains(t, "leaflab/Tiltfile", leaflabTF,
		"os.environ.get('LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED', 'true')")
	assertContains(t, "leaflab/Tiltfile", leaflabTF,
		"os.environ.get('LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED', 'true')")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED", "leaflab_api_setup_agent_changes_enabled")
	assertEnvWired(t, "leaflab/Tiltfile", leaflabTF, "LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED", "leaflab_mcp_setup_agent_changes_enabled")

	for _, binding := range []string{
		"leaflab_oidc_issuer=leaflab_setup_help_oidc_issuer",
		"whagent_jwks_url=leaflab_whagent_jwks_url",
		"whagent_issuer=leaflab_whagent_issuer",
		"leaflab_mcp_claim_url=leaflab_mcp_claim_url",
		"setup_help_enabled=leaflab_setup_help_enabled",
		"setup_help_whagent_address=leaflab_setup_help_whagent_address",
		"setup_help_agent_id=leaflab_setup_help_agent_id",
		"setup_help_client_id=leaflab_setup_help_client_id",
		"setup_help_client_secret=leaflab_setup_help_client_secret",
		"setup_help_token_url=leaflab_setup_help_token_url",
		"leaflab_api_setup_agent_changes_enabled=leaflab_api_setup_agent_changes_enabled",
		"leaflab_mcp_setup_agent_changes_enabled=leaflab_mcp_setup_agent_changes_enabled",
	} {
		assertContains(t, "leaflab/Tiltfile format()", leaflabTF, binding)
	}

	// whagent-net api auth, issuer and on-behalf-of allowlist.
	assertEnvWired(t, "whagent_net/Tiltfile", whagentTF, "GRPC_AUTH_MODE", "whagent_grpc_auth_mode")
	assertEnvWired(t, "whagent_net/Tiltfile", whagentTF, "WHAGENT_OIDC_AUDIENCE", "whagent_oidc_audience")
	assertEnvWired(t, "whagent_net/Tiltfile", whagentTF, "WHAGENT_ISSUER", "whagent_issuer")
	assertEnvWired(t, "whagent_net/Tiltfile", whagentTF, "WHAGENT_OIDC_ISSUER", "whagent_oidc_issuer")
	assertEnvWired(t, "whagent_net/Tiltfile", whagentTF, "WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS", "whagent_on_behalf_of_allowed_client_ids")

	for _, binding := range []string{
		"whagent_issuer=whagent_issuer",
		"whagent_grpc_auth_mode=whagent_grpc_auth_mode",
		"whagent_oidc_audience=whagent_oidc_audience",
		"whagent_on_behalf_of_allowed_client_ids=whagent_on_behalf_of_allowed_client_ids",
		"whagent_oidc_issuer=whagent_oidc_issuer",
	} {
		assertContains(t, "whagent_net/Tiltfile format()", whagentTF, binding)
	}
}

// TestSetupHelpDocsAndEnablementGate proves the operator doc is indexed and
// complete, every relevant ENV.md documents its variables, and the gate items
// remain unconfirmed checkboxes.
func TestSetupHelpDocsAndEnablementGate(t *testing.T) {
	setupHelp := mustRead(t, "leaflab/SETUP-HELP.md")
	toc := mustRead(t, "leaflab/TOC.md")
	uiENV := mustRead(t, "leaflab/ui/ENV.md")
	mcpENV := mustRead(t, "leaflab/mcp/ENV.md")
	apiENV := mustRead(t, "leaflab/api/ENV.md")
	whagentENV := mustRead(t, "whagent_net/ENV.md")

	assertContains(t, "leaflab/TOC.md", toc, "[SETUP-HELP.md](SETUP-HELP.md)")

	for _, heading := range []string{
		"## 1. Keycloak client and role",
		"## 2. Allowlist on whagent-net api",
		"## 3. Agent definition",
		"## 4. Network reachability",
		"## 5. JWKS, issuer and audience on leaflab-mcp and leaflab-api",
		"## 6. Environment variables",
		"## 7. Enabling the switch (gate)",
		"## Local Tilt walkthrough",
	} {
		assertContains(t, "leaflab/SETUP-HELP.md", setupHelp, heading)
	}

	if got := strings.Count(setupHelp, "### How its absence shows up"); got < 6 {
		t.Errorf("leaflab/SETUP-HELP.md has %d 'How its absence shows up' sections, want at least 6 (one per dependency)", got)
	}

	for _, v := range []string{
		"LEAFLAB_SETUP_HELP_ENABLED",
		"LEAFLAB_SETUP_HELP_WHAGENT_ADDRESS",
		"LEAFLAB_SETUP_HELP_AGENT_ID",
		"LEAFLAB_SETUP_HELP_CLIENT_ID",
		"LEAFLAB_SETUP_HELP_CLIENT_SECRET",
		"LEAFLAB_SETUP_HELP_TOKEN_URL",
		"LEAFLAB_SETUP_HELP_DAILY_MESSAGE_LIMIT",
	} {
		assertContains(t, "leaflab/ui/ENV.md", uiENV, "`"+v+"`")
	}
	for _, v := range []string{
		"LEAFLAB_MCP_WHAGENT_JWKS_URL",
		"LEAFLAB_MCP_WHAGENT_ISSUER",
		"LEAFLAB_MCP_WHAGENT_AUDIENCE",
		"LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED",
	} {
		assertContains(t, "leaflab/mcp/ENV.md", mcpENV, "`"+v+"`")
	}
	for _, v := range []string{
		"LEAFLAB_API_WHAGENT_JWKS_URL",
		"LEAFLAB_API_WHAGENT_ISSUER",
		"LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE",
		"LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED",
		"GRPC_OIDC_ISSUER",
	} {
		assertContains(t, "leaflab/api/ENV.md", apiENV, "`"+v+"`")
	}
	for _, v := range []string{
		"WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS",
		"WHAGENT_OIDC_ISSUER",
		"WHAGENT_OIDC_AUDIENCE",
		"WHAGENT_ISSUER",
	} {
		assertContains(t, "whagent_net/ENV.md", whagentENV, "`"+v+"`")
	}

	assertContains(t, "leaflab/SETUP-HELP.md", setupHelp,
		"Do not set `LEAFLAB_SETUP_HELP_ENABLED=true` in any dev or prod environment")
	assertContains(t, "leaflab/ui/ENV.md", uiENV,
		"Every non-local environment keeps this `false`")
	assertContains(t, "leaflab/mcp/ENV.md", mcpENV,
		"Every non-local environment keeps this `false`")
	assertContains(t, "leaflab/api/ENV.md", apiENV,
		"Every non-local environment keeps this `false`")
	for _, want := range []string{
		"LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED",
		"LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED",
		"`get_board_configuration`",
		"`propose_board_change`",
		"`get_board_change_status`",
	} {
		assertContains(t, "leaflab/SETUP-HELP.md", setupHelp, want)
	}

	gateRe := regexp.MustCompile(`(?s)## 7\. Enabling the switch \(gate\)(.*?)## Local Tilt walkthrough`)
	gateMatch := gateRe.FindStringSubmatch(setupHelp)
	if len(gateMatch) != 2 {
		t.Fatalf("could not isolate the enablement gate section in leaflab/SETUP-HELP.md")
	}
	gate := gateMatch[1]

	if got := strings.Count(gate, "[ ]"); got != 3 {
		t.Errorf("enablement gate has %d unchecked checklist items, want 3", got)
	}
	if strings.Contains(gate, "[x]") || strings.Contains(gate, "[X]") {
		t.Errorf("enablement gate must not have any item marked done without human confirmation")
	}
	gateFlat := strings.Join(strings.Fields(gate), " ")
	for _, want := range []string{
		"147a868c",
		"via the API, MCP and web UI",
		"through krill",
		"never a hand edit of",
		"checked the board content against real hardware",
		"none of the three was confirmed or marked done",
		"LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED",
		"LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED",
		"Mux guidance stays subject to the third item",
	} {
		assertContains(t, "enablement gate", gateFlat, want)
	}

	walkthroughRe := regexp.MustCompile(`(?s)## Local Tilt walkthrough.*?(?:\z)`)
	walkthrough := walkthroughRe.FindString(setupHelp)
	assertContains(t, "local Tilt walkthrough", walkthrough, "It was not run by this task")
	for _, dependency := range []string{
		"Keycloak client/role",
		"Allowlist",
		"`UpdateAgent` / agent definition",
		"Network reachability",
		"JWKS / issuer / audience",
		"Env vars / switch off / limit",
	} {
		assertContains(t, "local Tilt walkthrough status table", walkthrough, dependency)
	}
	if got := strings.Count(walkthrough, "**Unverified**"); got < 6 {
		t.Errorf("local Tilt walkthrough marks %d dependencies **Unverified**, want at least 6 (none was live-verified by this task)", got)
	}
}
