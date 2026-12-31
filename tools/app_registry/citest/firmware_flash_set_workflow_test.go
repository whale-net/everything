package citest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestReleaseFirmwareSignCarriesFlashSet(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string         `yaml:"uses"`
				Run  string         `yaml:"run"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatalf("parse release-firmware.yml: %v", err)
	}
	sign, ok := w.Jobs["sign"]
	if !ok {
		t.Fatal("no sign job")
	}
	carry, upload := -1, -1
	for i, s := range sign.Steps {
		if strings.Contains(s.Run, "unsigned/flash_set") && strings.Contains(s.Run, "signed/flash_set") {
			carry = i
			if !strings.Contains(s.Run, "cp ") || !strings.Contains(s.Run, "signed/flash_set") {
				t.Errorf("sign job step does not copy unsigned/flash_set into signed/: %q", s.Run)
			}
		}
		if strings.HasPrefix(s.Uses, "actions/upload-artifact") && s.With["name"] == "${{ inputs.signed_artifact }}" {
			upload = i
		}
	}
	if carry < 0 {
		t.Fatal("sign job does not carry unsigned/flash_set into the signed artifact")
	}
	if upload < 0 {
		t.Fatal("sign job does not upload the signed artifact")
	}
	if carry > upload {
		t.Error("flash set must be copied into signed/ before upload-artifact runs")
	}
	if !strings.Contains(sign.Steps[carry].Run, "-d unsigned/flash_set") {
		t.Error("sign job must fail when the unsigned flash set is missing")
	}
}
