package citest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const leaflabImportSecret = "s3cr3t-leaflab-publisher-value"

type leaflabImportStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

type leaflabImportJob struct {
	Needs    string `yaml:"needs"`
	If       string `yaml:"if"`
	Strategy struct {
		FailFast *bool `yaml:"fail-fast"`
		Matrix   struct {
			Env []string `yaml:"env"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
	Env   map[string]string   `yaml:"env"`
	Steps []leaflabImportStep `yaml:"steps"`
}

func loadLeaflabImportJob(t *testing.T) leaflabImportJob {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	node, ok := w.Jobs["import-leaflab"]
	if !ok {
		t.Fatal("no import-leaflab job")
	}
	var job leaflabImportJob
	if err := node.Decode(&job); err != nil {
		t.Fatal(err)
	}
	return job
}

func leaflabImportStepByName(t *testing.T, job leaflabImportJob, name string) leaflabImportStep {
	t.Helper()
	for _, s := range job.Steps {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no step named %q", name)
	return leaflabImportStep{}
}

// runStepScript runs a step's script as the runner does, with only env set.
func runStepScript(t *testing.T, script string, env ...string) string {
	t.Helper()
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("step script failed: %v\n%s", err, out)
	}
	return string(out)
}

func TestLeaflabImportRunsOnlyAfterSensorboardRecord(t *testing.T) {
	job := loadLeaflabImportJob(t)
	if job.Needs != "publish" {
		t.Errorf("needs = %q, want publish", job.Needs)
	}
	want := "${{ !cancelled() && needs.publish.result == 'success' && inputs.app == 'leaflab/sensorboard' }}"
	if job.If != want {
		t.Errorf("if = %q, want %q", job.If, want)
	}
	if got := strings.Join(job.Strategy.Matrix.Env, ","); got != "DEV,PROD" {
		t.Errorf("matrix env = %q, want DEV,PROD", got)
	}
	if job.Strategy.FailFast == nil || *job.Strategy.FailFast {
		t.Error("fail-fast must be false so one environment cannot cancel the other")
	}
}

// A skipped environment must do nothing past the configuration check.
func TestLeaflabImportStepsGatedOnConfiguration(t *testing.T) {
	steps := loadLeaflabImportJob(t).Steps
	if len(steps) < 2 || steps[0].ID != "config" || steps[0].If != "" {
		t.Fatalf("first step must be the unconditional config check, got %+v", steps)
	}
	for _, s := range steps[1:] {
		if s.If != "steps.config.outputs.configured == 'true'" {
			t.Errorf("step %q%q is not gated on the config check: if=%q", s.Name, s.Uses, s.If)
		}
	}
	for _, s := range steps {
		if strings.Contains(s.Run, "${{") {
			t.Errorf("step %q interpolates an expression into its script", s.Name)
		}
	}
}

func TestLeaflabImportConfigCheckSkipsWithWarning(t *testing.T) {
	step := leaflabImportStepByName(t, loadLeaflabImportJob(t), "Check LeafLab configuration")
	settings := []struct{ env, reported, value string }{
		{"LEAFLAB_API_ADDRESS", "variable LEAFLAB_API_ADDRESS_PROD", "api.example.test:443"},
		{"GRPC_AUTH_TOKEN_URL", "variable LEAFLAB_AUTH_TOKEN_URL_PROD", "https://auth.example.test/token"},
		{"CLIENT_SECRET", "secret LEAFLAB_FIRMWARE_PUBLISHER_CLIENT_SECRET_PROD", leaflabImportSecret},
	}
	// Every subset of the three settings; bit i set means settings[i] is absent.
	for mask := 0; mask < 1<<len(settings); mask++ {
		output := filepath.Join(t.TempDir(), "github_output")
		env := []string{"LEAFLAB_ENV=PROD", "GITHUB_OUTPUT=" + output}
		for i, s := range settings {
			value := s.value
			if mask&(1<<i) != 0 {
				value = ""
			}
			env = append(env, s.env+"="+value)
		}
		log := runStepScript(t, step.Run, env...)
		got, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		want := "configured=true\n"
		if mask != 0 {
			want = "configured=false\n"
		}
		if string(got) != want {
			t.Errorf("mask %03b: output %q, want %q", mask, got, want)
		}
		if warned := strings.Contains(log, "::warning "); warned != (mask != 0) {
			t.Errorf("mask %03b: warned=%v, log %q", mask, warned, log)
		}
		for i, s := range settings {
			if named := strings.Contains(log, s.reported); named != (mask&(1<<i) != 0) {
				t.Errorf("mask %03b: %q named=%v, log %q", mask, s.reported, named, log)
			}
		}
		if strings.Contains(log+string(got), leaflabImportSecret) {
			t.Errorf("mask %03b: the client secret was printed", mask)
		}
	}
}

// The import script, run against a stub bazel, hands the client the settings it
// reads and keeps the secret off the command line and out of the log.
func TestLeaflabImportStepInvokesClient(t *testing.T) {
	job := loadLeaflabImportJob(t)
	step := leaflabImportStepByName(t, job, "Import firmware release")
	for _, name := range []string{"LEAFLAB_API_ADDRESS", "GRPC_AUTH_TOKEN_URL"} {
		if job.Env[name] == "" {
			t.Errorf("job env does not set %s", name)
		}
	}
	if want := "${{ secrets[format('LEAFLAB_FIRMWARE_PUBLISHER_CLIENT_SECRET_{0}', matrix.env)] }}"; step.Env["GRPC_AUTH_CLIENT_SECRET"] != want {
		t.Errorf("GRPC_AUTH_CLIENT_SECRET = %q, want %q", step.Env["GRPC_AUTH_CLIENT_SECRET"], want)
	}

	bin := t.TempDir()
	record := filepath.Join(bin, "record")
	stub := "#!/bin/sh\necho \"$GRPC_AUTH_CLIENT_ID $*\" > \"$RECORD\"\n"
	if err := os.WriteFile(filepath.Join(bin, "bazel"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	for env, clientID := range map[string]string{
		"DEV":  "leaflab-firmware-publisher-dev",
		"PROD": "leaflab-firmware-publisher-prod",
	} {
		log := runStepScript(t, step.Run, "PATH="+bin+":/usr/bin:/bin", "RECORD="+record,
			"LEAFLAB_ENV="+env, "BUILD_NUMBER=7", "GRPC_AUTH_CLIENT_SECRET="+leaflabImportSecret)
		got, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		want := clientID + " run //leaflab/firmwareimport -- --build-number 7\n"
		if string(got) != want {
			t.Errorf("%s: bazel got %q, want %q", env, got, want)
		}
		if strings.Contains(log, leaflabImportSecret) {
			t.Errorf("%s: the client secret was printed", env)
		}
	}
}

// Without inherited secrets every environment would be skipped as unconfigured.
func TestLeaflabImportSecretsReachTheReusableWorkflow(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-v2.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Uses    string `yaml:"uses"`
			Secrets any    `yaml:"secrets"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	found := false
	for name, j := range w.Jobs {
		if j.Uses != "./.github/workflows/release-firmware.yml" {
			continue
		}
		found = true
		if j.Secrets != "inherit" {
			t.Errorf("job %s: secrets = %v, want inherit", name, j.Secrets)
		}
	}
	if !found {
		t.Fatal("release-v2.yml does not call release-firmware.yml")
	}
}
