package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

// queueMCPReadRunfile reads a file staged in this test's runfiles.
func queueMCPReadRunfile(t *testing.T, name string) string {
	t.Helper()
	for _, candidate := range []string{
		name,
		"_main/" + name,
	} {
		path, err := runfiles.Rlocation(candidate)
		if err != nil {
			continue
		}
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
	}
	t.Fatalf("%s not found in runfiles", name)
	return ""
}

// The release metadata must keep the chart's queue-mcp deployment shape: an
// internal-api on port 8000 with the /health probe and OTLP/tracing flags.
func TestQueueMCPReleaseMetadataDeploysStaticService(t *testing.T) {
	raw := queueMCPReadRunfile(t, "friendly_computing_machine/queue-mcp_metadata_metadata.json")
	var meta struct {
		Name        string   `json:"name"`
		AppType     string   `json:"app_type"`
		Port        int      `json:"port"`
		Replicas    int      `json:"replicas"`
		RepoName    string   `json:"repo_name"`
		Args        []string `json:"args"`
		HealthCheck struct {
			Enabled bool   `json:"enabled"`
			Path    string `json:"path"`
		} `json:"health_check"`
	}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		t.Fatalf("decode queue-mcp metadata: %v\n%s", err, raw)
	}
	if meta.Name != "queue-mcp" || meta.RepoName != "friendly-computing-machine-queue-mcp" {
		t.Errorf("name/repo_name = %q/%q, want queue-mcp/friendly-computing-machine-queue-mcp", meta.Name, meta.RepoName)
	}
	if meta.AppType != "internal-api" {
		t.Errorf("app_type = %q, want internal-api", meta.AppType)
	}
	if meta.Port != 8000 {
		t.Errorf("port = %d, want 8000", meta.Port)
	}
	if meta.Replicas != 1 {
		t.Errorf("replicas = %d, want 1", meta.Replicas)
	}
	if !meta.HealthCheck.Enabled || meta.HealthCheck.Path != "/health" {
		t.Errorf("health_check = %+v, want enabled /health", meta.HealthCheck)
	}
	for _, flag := range []string{"--log-otlp", "--log-tracing"} {
		found := false
		for _, arg := range meta.Args {
			if arg == flag {
				found = true
			}
		}
		if !found {
			t.Errorf("args %v do not include %s", meta.Args, flag)
		}
	}
}

// The chart renders an internal-api Service as <repo_name>-<env>-service, so
// the Tilt default and the docs must use that exact dev address.
func TestQueueMCPAudienceMatchesRenderedServiceName(t *testing.T) {
	const service = "friendly-computing-machine-queue-mcp-dev-service"
	const address = "http://" + service + "."

	for _, path := range []string{
		"friendly_computing_machine/Tiltfile",
		"friendly_computing_machine/ENV.md",
		"friendly_computing_machine/.env.example",
	} {
		content := queueMCPReadRunfile(t, path)
		if !strings.Contains(content, service) {
			t.Errorf("%s does not mention the rendered Service name %s", path, service)
		}
		if !strings.Contains(content, address) {
			t.Errorf("%s does not mention the rendered Service address prefix %s", path, address)
		}
	}

	tilt := queueMCPReadRunfile(t, "friendly_computing_machine/Tiltfile")
	wantDefault := "http://" + service + ".{}.svc.cluster.local:8000/"
	if !strings.Contains(tilt, wantDefault) {
		t.Errorf("Tiltfile FCM_MCP_AUDIENCE default is not %q", wantDefault)
	}
}
