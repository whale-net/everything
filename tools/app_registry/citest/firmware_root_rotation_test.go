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
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, s := range w.Jobs["check-roots"].Steps {
		script += s.Run + "\n"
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
