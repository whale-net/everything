package citest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func readFirst(t *testing.T, paths ...string) string {
	t.Helper()
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			return string(b)
		}
	}
	t.Fatalf("none of %v found; check the data dependency", paths)
	return ""
}

// No hand-dispatched workflow may exist or sign firmware.
func TestNoHandDispatchedFirmwareWorkflow(t *testing.T) {
	dir := filepath.Join(githubDir(t), "workflows")
	if _, err := os.Stat(filepath.Join(dir, "release-sensorboard-firmware.yml")); err == nil {
		t.Fatal("release-sensorboard-firmware.yml must not exist")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "release-firmware.yml" {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		var w struct {
			On any `yaml:"on"`
		}
		if yaml.Unmarshal(b, &w) != nil {
			continue
		}
		s := string(b)
		for _, bad := range []string{"ci_sign", "FIRMWARE_SIGN_COMMAND", "firmware-signing"} {
			// release-v2.yml only mentions the Environment in comments.
			for _, line := range strings.Split(s, "\n") {
				if strings.Contains(line, bad) && !strings.HasPrefix(strings.TrimSpace(line), "#") {
					t.Errorf("%s must not sign firmware (%q): %s", e.Name(), bad, line)
				}
			}
		}
	}
	rf, err := os.ReadFile(filepath.Join(dir, "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(rf, &w); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.On["workflow_dispatch"]; ok {
		t.Error("release-firmware.yml must be workflow_call only")
	}
	if !strings.Contains(string(rf), "vars.FIRMWARE_SIGN_COMMAND") {
		t.Error("sign job must invoke FIRMWARE_SIGN_COMMAND")
	}
	if _, err := os.Stat("../../firmware/ci_sign.py"); err != nil {
		if _, err2 := os.Stat("tools/firmware/ci_sign.py"); err2 != nil {
			t.Log("ci_sign.py not visible in runfiles layout")
		}
	}
}

func TestDocsDescribeSingleFlow(t *testing.T) {
	deploy := readFirst(t, "tools/app_registry/DEPLOY.md", "../DEPLOY.md", "DEPLOY.md")
	env := readFirst(t, "tools/app_registry/ENV.md", "../ENV.md", "ENV.md")
	for name, doc := range map[string]string{"DEPLOY.md": deploy, "ENV.md": env} {
		if strings.Contains(doc, "release-sensorboard-firmware") {
			t.Errorf("%s refers to the hand-dispatched workflow", name)
		}
		for _, want := range []string{"TriggerRelease", "firmware-signing", "MAJOR*1,000,000 + MINOR*1,000 + PATCH", "Unix"} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
	}
	if !strings.Contains(deploy, "approval") || !strings.Contains(deploy, "live-only checks (unverified)") {
		t.Error("DEPLOY.md must document approval and the unverified live checklist")
	}
}
