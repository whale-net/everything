package citest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A release that fails the root-rotation check must never reach signing.
func TestReleaseFirmwareRootRotationCheckGatesSigning(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Needs any    `yaml:"needs"`
			If    string `yaml:"if"`
			Steps []struct {
				Run  string         `yaml:"run"`
				Uses string         `yaml:"uses"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	var script string
	var cliFromSource bool
	for _, s := range w.Jobs["check-roots"].Steps {
		script += s.Run + "\n"
		if strings.HasSuffix(s.Uses, "/download-release-tools") {
			cliFromSource = s.With["source"] == "source"
		}
		if strings.HasPrefix(s.Uses, "actions/checkout") && s.With["ref"] != nil {
			t.Errorf("check-roots must run the workflow's own ref, got ref %v", s.With["ref"])
		}
	}
	if !cliFromSource {
		t.Error("check-roots must build the CLI from source; a published one may lack the output it reads")
	}
	if !strings.Contains(script, `--commit "$GIT_COMMIT"`) {
		t.Error("check-roots does not check the released commit")
	}
	if !strings.Contains(script, "tools.firmware.root_slots check-rotation") {
		t.Error("check-roots does not run the rotation check")
	}
	sign := w.Jobs["sign"]
	needs, _ := sign.Needs.([]any)
	if !slices.Contains(needs, any("check-roots")) {
		t.Errorf("sign must need check-roots, needs=%v", sign.Needs)
	}
	if !strings.Contains(sign.If, "needs.check-roots.result == 'success'") {
		t.Errorf("sign must require check-roots success, if=%q", sign.If)
	}
}
