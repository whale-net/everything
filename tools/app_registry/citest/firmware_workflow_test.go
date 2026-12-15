package citest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type callInput struct {
	Type     string `yaml:"type"`
	Required bool   `yaml:"required"`
}

type firmwareWorkflow struct {
	On struct {
		WorkflowCall struct {
			Inputs map[string]callInput `yaml:"inputs"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
	Jobs map[string]struct {
		Needs any `yaml:"needs"`
	} `yaml:"jobs"`
}

func loadFirmwareWorkflow(t *testing.T) firmwareWorkflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w firmwareWorkflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatalf("parse release-firmware.yml: %v", err)
	}
	return w
}

func TestReleaseFirmwareInputsTypedAndRequired(t *testing.T) {
	w := loadFirmwareWorkflow(t)
	for _, name := range []string{"app", "channel", "build_number", "git_commit", "image_artifact", "hardware_target"} {
		in, ok := w.On.WorkflowCall.Inputs[name]
		if !ok {
			t.Errorf("workflow_call input %q not declared", name)
			continue
		}
		if in.Type == "" {
			t.Errorf("input %q has no type", name)
		}
		if !in.Required {
			t.Errorf("input %q is not required: true", name)
		}
	}
}

func TestReleaseFirmwareValidationPrecedesSign(t *testing.T) {
	w := loadFirmwareWorkflow(t)
	if _, ok := w.Jobs["validate"]; !ok {
		t.Fatal("no validate job")
	}
	sign, ok := w.Jobs["sign"]
	if !ok {
		t.Fatal("no sign job")
	}
	found := false
	switch n := sign.Needs.(type) {
	case string:
		found = n == "validate"
	case []any:
		for _, v := range n {
			found = found || v == "validate"
		}
	}
	if !found {
		t.Errorf("sign job must need validate, needs=%v", sign.Needs)
	}
}

func TestReleaseFirmwarePublishRecordsViaFirmwareOnly(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	pub, ok := w.Jobs["publish"]
	if !ok {
		t.Fatal("no publish job")
	}
	var script string
	for _, s := range pub.Steps {
		script += s.Run + "\n"
	}
	for _, want := range []string{"blob upload", "firmware record", "--workflow-run-id", "--build-number"} {
		if !strings.Contains(script, want) {
			t.Errorf("publish job does not run %q", want)
		}
	}
	for _, bad := range []string{"release-helper", "finalize", "artifact publish", "release publish"} {
		if strings.Contains(script, bad) {
			t.Errorf("publish job must not use the generic path (%q)", bad)
		}
	}
}
