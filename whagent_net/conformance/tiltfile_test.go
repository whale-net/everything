// Package conformance holds structural conformance tests for whagent-net's
// Tiltfile (mirrors tools/app_registry/conformance's pattern). These tests
// read the real checked-in Tiltfile as data (never a copy or a fixture) so
// a regression in the local-dev wiring is caught directly, not by proxy.
package conformance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// whagentNetDir locates whagent_net, using BUILD.bazel (staged as a data
// dependency via the "build_file" filegroup) as the marker file. Bazel
// stages data relative to the runfiles root; a plain `go test` run from
// this package's own directory finds it by walking up.
func whagentNetDir(t *testing.T) string {
	t.Helper()
	for _, c := range []string{".", "..", "../..", "../../..", "../../../.."} {
		marker := filepath.Join(c, "whagent_net", "BUILD.bazel")
		if st, err := os.Stat(marker); err == nil && !st.IsDir() {
			return filepath.Join(c, "whagent_net")
		}
	}
	t.Fatal("could not locate whagent_net/BUILD.bazel -- check the data dependency in BUILD.bazel")
	return ""
}

// mustReadFile reads a file relative to whagentNetDir, failing the test on
// any error.
func mustReadFile(t *testing.T, rel string) string {
	t.Helper()
	dir := whagentNetDir(t)
	b, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatalf("read %s: %v (check the data dependency in BUILD.bazel)", rel, err)
	}
	return string(b)
}

// TestTiltfile_APIWorkerUIShareRabbitMQURL is a regression test for issue
// #2341 (FR5 StreamEvents): whagent-net-api's deployment block must set
// RABBITMQ_URL from the same top-level rabbitmq_url binding that
// whagent-net-worker and whagent-net-ui already use. Without it, api's
// initializeEventsConsumer degrades non-fatally and StreamEvents always
// reports Unavailable in the default dev environment (validation finding
// #2338, part (a)).
func TestTiltfile_APIWorkerUIShareRabbitMQURL(t *testing.T) {
	tf := mustReadFile(t, "Tiltfile")

	// rabbitmq_url must be computed exactly once. If a second,
	// independently-computed rabbitmq_url ever appears, this test must
	// catch it even though the variable name would still match below.
	assigns := regexp.MustCompile(`(?m)^rabbitmq_url\s*=`).FindAllString(tf, -1)
	if len(assigns) != 1 {
		t.Fatalf("expected exactly 1 top-level `rabbitmq_url = ...` assignment in the Tiltfile, found %d",
			len(assigns))
	}

	// Every k8s_yaml(blob("""...""").format(...)) block that declares a
	// RABBITMQ_URL container env var must pass rabbitmq_url as the
	// format() keyword feeding it -- i.e. the exact same bound variable,
	// not a copy or a re-derived value.
	blockRe := regexp.MustCompile(`(?s)k8s_yaml\(blob\(""".*?"""\.format\(.*?\)\)\)`)
	blocks := blockRe.FindAllString(tf, -1)
	if len(blocks) < 3 {
		t.Fatalf("expected at least 3 k8s_yaml(blob(...).format(...)) blocks in the Tiltfile, found %d -- "+
			"check the data dependency in BUILD.bazel", len(blocks))
	}

	checked := map[string]bool{}
	for _, b := range blocks {
		if !strings.Contains(b, "name: RABBITMQ_URL") {
			continue // this component doesn't set RABBITMQ_URL at all
		}
		if !strings.Contains(b, `value: "{rabbitmq_url}"`) {
			t.Errorf("a Tiltfile block sets RABBITMQ_URL but not from the {rabbitmq_url} placeholder:\n%s", b)
			continue
		}
		if !strings.Contains(b, "rabbitmq_url=rabbitmq_url") {
			t.Errorf("a Tiltfile block's RABBITMQ_URL env var is not fed from the same "+
				"rabbitmq_url binding via .format(rabbitmq_url=rabbitmq_url, ...):\n%s", b)
			continue
		}
		for _, name := range []string{"whagent-net-api", "whagent-net-worker", "whagent-net-ui"} {
			if strings.Contains(b, "name: "+name+"\n") || strings.Contains(b, "app: "+name+"\n") {
				checked[name] = true
			}
		}
	}

	for _, name := range []string{"whagent-net-api", "whagent-net-worker", "whagent-net-ui"} {
		if !checked[name] {
			t.Errorf("did not find a Tiltfile block for %s that sets RABBITMQ_URL from rabbitmq_url -- "+
				"api/worker/ui must all source their RabbitMQ URL from the same value (issue #2341)", name)
		}
	}
}

// TestTiltfile_UIAgentAdminRoleWired proves the ui Deployment sets
// WHAGENT_AGENT_ADMIN_ROLE from the top-level whagent_agent_admin_role
// binding, whose local-dev default is the role argok8s dev/prod uses. Without
// this the AUTH_MODE=none editor/format/check routes return 403 in Tilt
// (validation finding af1e25f0-9583-4da1-b18e-e6c7f905bd65).
func TestTiltfile_UIAgentAdminRoleWired(t *testing.T) {
	tf := mustReadFile(t, "Tiltfile")

	assigns := regexp.MustCompile(`(?m)^whagent_agent_admin_role\s*=`).FindAllString(tf, -1)
	if len(assigns) != 1 {
		t.Fatalf("expected exactly 1 top-level `whagent_agent_admin_role = ...` assignment in the Tiltfile, found %d", len(assigns))
	}
	assignRe := regexp.MustCompile(`(?m)^whagent_agent_admin_role\s*=\s*os\.environ\.get\(\s*['"]WHAGENT_AGENT_ADMIN_ROLE['"]\s*,\s*['"]([^'"]*)['"]\s*\)`)
	m := assignRe.FindStringSubmatch(tf)
	if m == nil {
		t.Fatalf("whagent_agent_admin_role must be os.environ.get('WHAGENT_AGENT_ADMIN_ROLE', <default>)")
	}
	if m[1] != "whagent-agents-admin" {
		t.Errorf("whagent_agent_admin_role default = %q, want %q (the argok8s dev/prod value)", m[1], "whagent-agents-admin")
	}

	blockRe := regexp.MustCompile(`(?s)k8s_yaml\(blob\(""".*?"""\.format\(.*?\)\)\)`)
	blocks := blockRe.FindAllString(tf, -1)
	checked := 0
	for _, b := range blocks {
		if !strings.Contains(b, "name: whagent-net-ui\n") {
			continue
		}
		checked++
		if !strings.Contains(b, "- name: WHAGENT_AGENT_ADMIN_ROLE\n") {
			t.Errorf("whagent-net-ui Deployment does not set WHAGENT_AGENT_ADMIN_ROLE")
		}
		if !strings.Contains(b, `value: "{whagent_agent_admin_role}"`) {
			t.Errorf("whagent-net-ui WHAGENT_AGENT_ADMIN_ROLE is not sourced from {whagent_agent_admin_role}")
		}
		if !strings.Contains(b, "whagent_agent_admin_role=whagent_agent_admin_role") {
			t.Errorf("whagent-net-ui .format() does not pass whagent_agent_admin_role=whagent_agent_admin_role")
		}
	}
	if checked != 1 {
		t.Fatalf("expected exactly 1 whagent-net-ui Deployment block, found %d", checked)
	}
}

// TestTiltfile_FormatBlocksSupplyEveryPlaceholder guards against a manifest
// template using a {name} placeholder that its .format() call omits, which
// makes the Tiltfile fail to load with KeyError.
func TestTiltfile_FormatBlocksSupplyEveryPlaceholder(t *testing.T) {
	tf := mustReadFile(t, "Tiltfile")

	blockRe := regexp.MustCompile(`(?s)k8s_yaml\(blob\(""".*?"""\.format\(.*?\)\)\)`)
	blocks := blockRe.FindAllString(tf, -1)
	if len(blocks) < 5 {
		t.Fatalf("expected at least 5 k8s_yaml(blob(...).format(...)) blocks in the Tiltfile, found %d -- "+
			"check the data dependency in BUILD.bazel", len(blocks))
	}

	placeholderRe := regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)
	kwargRe := regexp.MustCompile(`(?m)(?:^|,)\s*([A-Za-z_][A-Za-z0-9_]*)\s*=`)

	sawAdminRole := false
	for i, b := range blocks {
		open := strings.Index(b, `""".format(`)
		if open < 0 {
			t.Fatalf("block %d does not end with a .format() call:\n%s", i+1, b)
		}
		body := b[:open]
		args := b[open+len(`""".format(`) : len(b)-len(`)))`)]

		kwargs := map[string]bool{}
		for _, m := range kwargRe.FindAllStringSubmatch(args, -1) {
			kwargs[m[1]] = true
		}

		for _, m := range placeholderRe.FindAllStringSubmatchIndex(body, -1) {
			// Skip doubled braces, which are literal braces in .format strings.
			if m[0] > 0 && body[m[0]-1] == '{' {
				continue
			}
			if m[1] < len(body) && body[m[1]] == '}' {
				continue
			}
			name := body[m[2]:m[3]]
			if !kwargs[name] {
				t.Errorf("block %d uses {%s} in its YAML but .format(...) does not pass %s=... (Tiltfile load fails with KeyError)",
					i+1, name, name)
			}
			if name == "whagent_api_admin_role" {
				sawAdminRole = true
			}
		}
	}
	if !sawAdminRole {
		t.Errorf("no format block uses {whagent_api_admin_role}; expected the api Deployment to wire WHAGENT_API_ADMIN_ROLE")
	}
}

// TestTiltfile_MCPOAuthEnvGatedBehindFlag (issue #2342/FR9) used to prove
// whagent-net-mcp's PG_DATABASE_URL and the three WHAGENT_MCP_KEYCLOAK_*
// vars were only wired behind an ENABLE_WHAGENT_NET_MCP_OAUTH flag, since
// the RFC 8693 impersonation-exchange path they configured
// (main.go's then initializeTokenExchange) fatally crash-looped mcp on a
// partial config. Issue #2430 (FR19, plan #2421) deleted that exchange
// path -- server/tokenexchange.go, WHAGENT_MCP_KEYCLOAK_*, and the gate
// itself -- entirely, not left dormant: current initializeAuthDeps never
// treats any combination of its inputs as fatal in this way, so there is
// nothing left for a regression test to protect here. See
// whagent_net/ENV.md's "`mcp` server" section and ARCHITECTURE.md's
// "Identity and auth chaining" for the delegated-grant path that replaced
// it.
