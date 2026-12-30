package citest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Exactly one production key reaches the signer, the one the pre-approval check judged.
func TestReleaseFirmwareSignsWithOnlyTheSelectedKeySlot(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	type step struct {
		Run string            `yaml:"run"`
		Env map[string]string `yaml:"env"`
	}
	var w struct {
		Jobs map[string]struct {
			Outputs map[string]string `yaml:"outputs"`
			Steps   []step            `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	const selected = "${{ needs.validate.outputs.key_slot }}"
	if w.Jobs["validate"].Outputs["key_slot"] == "" {
		t.Error("validate must output the resolved key_slot")
	}
	var checked bool
	for _, s := range w.Jobs["check-roots"].Steps {
		if strings.Contains(s.Run, "tools.firmware.key_slots check-signer") {
			checked = s.Env["KEY_SLOT"] == selected && strings.Contains(s.Run, `--slot "$KEY_SLOT"`)
		}
	}
	if !checked {
		t.Error("check-roots must check the selected slot's signer before approval")
	}

	// A missing secret must yield empty, never fall back to the other slot's key.
	const key = "${{ (needs.validate.outputs.key_slot == '0' && secrets.FIRMWARE_SIGNING_KEY) || " +
		"(needs.validate.outputs.key_slot == '1' && secrets.FIRMWARE_SIGNING_KEY_SLOT_1) || '' }}"
	var signers, guards int
	for _, s := range w.Jobs["sign"].Steps {
		if s.Env["SIGNING_KEY"] != "" {
			signers++
			if s.Env["SIGNING_KEY"] != key || s.Env["KEY_SLOT"] != selected {
				t.Errorf("sign step env: SIGNING_KEY=%q KEY_SLOT=%q", s.Env["SIGNING_KEY"], s.Env["KEY_SLOT"])
			}
		}
		if s.Env["ENVIRONMENT_KEY_SLOT"] == "${{ vars.FIRMWARE_KEY_SLOT }}" {
			guards++
		}
	}
	if signers != 1 || guards != 1 {
		t.Errorf("want one signing step and one slot-mismatch guard, got %d and %d", signers, guards)
	}
	if n := strings.Count(string(data), "secrets.FIRMWARE_SIGNING_KEY"); n != 2 {
		t.Errorf("signing secrets are referenced %d times, want only the signing step's 2", n)
	}
}
