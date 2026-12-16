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
	for _, name := range []string{"app", "build_number", "git_commit", "image_artifact", "hardware_target"} {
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

func TestReleaseFirmwareChannelOptionalDefaultsProd(t *testing.T) {
	in, ok := loadFirmwareWorkflow(t).On.WorkflowCall.Inputs["channel"]
	if !ok || in.Required {
		t.Errorf("channel must be declared and optional, got %+v ok=%v", in, ok)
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

func TestReleaseFirmwareRerunReusesSignedArtifact(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []struct {
				ID   string         `yaml:"id"`
				Name string         `yaml:"name"`
				If   string         `yaml:"if"`
				Uses string         `yaml:"uses"`
				Run  string         `yaml:"run"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "signed-firmware-${{ inputs.build_number }}") {
		t.Error("bare signed-firmware-<build> name found; the artifact name must include the app")
	}
	v2, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-v2.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(v2), "signed_artifact: signed-firmware-${{ matrix.domain }}-${{ matrix.app }}-${{ matrix.build_number }}") {
		t.Error("release-v2 must pass a signed_artifact name that includes domain, app and build number")
	}
	signedUpload := false
	for _, s := range w.Jobs["sign"].Steps {
		if strings.HasPrefix(s.Uses, "actions/upload-artifact") && s.With["name"] == "${{ inputs.signed_artifact }}" {
			signedUpload = true
			if r, ok := s.With["retention-days"]; !ok || r == nil {
				t.Error("signed-firmware upload must set retention-days")
			}
		}
	}
	if !signedUpload {
		t.Error("sign job does not upload signed-firmware artifact")
	}
	downloads, expiry := false, false
	for _, s := range w.Jobs["publish"].Steps {
		if strings.Contains(s.Run, "sign") && strings.Contains(s.Run, "SIGN_COMMAND") {
			t.Error("publish must not sign")
		}
		if strings.HasPrefix(s.Uses, "actions/download-artifact") {
			if n, _ := s.With["name"].(string); n == "${{ inputs.signed_artifact }}" {
				downloads = true
			}
		}
		if strings.Contains(s.If, "download_signed") && strings.Contains(s.Run, "expired") && strings.Contains(s.Run, "new release run is required") {
			expiry = true
		}
	}
	if !downloads {
		t.Error("publish must download the signed-firmware artifact")
	}
	if !expiry {
		t.Error("publish lacks the expired-artifact failure step")
	}
}

func TestReleaseFirmwareEmptyBucketNamesRepoVariable(t *testing.T) {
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
	ok := false
	for _, s := range w.Jobs["validate"].Steps {
		if strings.Contains(s.Run, "storage_bucket is empty") && strings.Contains(s.Run, "APP_REGISTRY_FIRMWARE_BUCKET") {
			ok = true
		}
	}
	if !ok {
		t.Error("validate empty-bucket failure must name APP_REGISTRY_FIRMWARE_BUCKET")
	}
}

// The release-tools artifact holds tools/app-registry at its root; the publish
// job's download path joined with that must equal the path the run step invokes.
func TestReleaseFirmwarePublishCLIPathResolves(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
				Run  string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	var dlPath, script string
	found := false
	for _, s := range w.Jobs["publish"].Steps {
		if strings.HasPrefix(s.Uses, "actions/download-artifact") && strings.Contains(s.With["name"], "app_registry_cli_artifact") {
			dlPath, found = s.With["path"], true
		}
		script += s.Run + "\n"
	}
	if !found {
		t.Fatal("publish job does not download the app-registry CLI artifact")
	}
	got := filepath.Clean(filepath.Join(dlPath, "tools", "app-registry"))
	want := ""
	for _, line := range strings.Split(script, "\n") {
		if i := strings.Index(line, `APP_REGISTRY_CLI="$PWD/`); i >= 0 {
			rest := line[i+len(`APP_REGISTRY_CLI="$PWD/`):]
			want = filepath.Clean(strings.TrimSuffix(strings.TrimSpace(rest), `"`))
		}
	}
	if want == "" {
		t.Fatal("publish job does not set APP_REGISTRY_CLI from $PWD")
	}
	if got != want {
		t.Errorf("artifact lands at %q but publish invokes %q", got, want)
	}
}

// artifactRetention returns retention-days of the upload-artifact step with the given artifact name
// ("" matches an expression-valued name such as ${{ inputs.signed_artifact }} via prefix "${{").
func artifactRetention(t *testing.T, file, namePrefix string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", file))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string         `yaml:"uses"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	for _, j := range w.Jobs {
		for _, s := range j.Steps {
			name, _ := s.With["name"].(string)
			if strings.HasPrefix(s.Uses, "actions/upload-artifact") && strings.HasPrefix(name, namePrefix) {
				if n, ok := s.With["retention-days"].(int); ok {
					return n
				}
				t.Fatalf("%s: upload of %q has no integer retention-days", file, namePrefix)
			}
		}
	}
	t.Fatalf("%s: no upload-artifact step named %q", file, namePrefix)
	return 0
}

func TestReleaseToolsRetentionCoversSignedArtifact(t *testing.T) {
	tools := artifactRetention(t, "release-v2.yml", "release-tools")
	signed := artifactRetention(t, "release-firmware.yml", "${{ inputs.signed_artifact")
	if tools < signed {
		t.Errorf("release-tools retention-days %d < signed-firmware %d; publish re-run needs the CLI", tools, signed)
	}
}

func TestReleaseFirmwarePublishPassesTrustAnchorMarkerToRecord(t *testing.T) {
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
	var script string
	for _, s := range w.Jobs["publish"].Steps {
		script += s.Run + "\n"
	}
	if !strings.Contains(script, "trust_anchor_marker // empty' signed/provenance.json") {
		t.Error("publish does not read trust_anchor_marker from signed/provenance.json")
	}
	if !strings.Contains(script, `firmware record`) || !strings.Contains(script, `--trust-anchor-marker "$MARKER"`) {
		t.Error("firmware record call does not receive --trust-anchor-marker")
	}
}
