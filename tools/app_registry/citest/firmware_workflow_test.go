package citest

import (
	"os"
	"os/exec"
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

func TestReleaseFirmwareHasNoChannelInput(t *testing.T) {
	if _, ok := loadFirmwareWorkflow(t).On.WorkflowCall.Inputs["channel"]; ok {
		t.Error("channel input must not be declared; every run is prod")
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

// releaseFirmwareJobRunScript returns the concatenated run scripts of a job's steps.
func releaseFirmwareJobRunScript(t *testing.T, job string) string {
	t.Helper()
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
		t.Fatalf("parse release-firmware.yml: %v", err)
	}
	j, ok := w.Jobs[job]
	if !ok {
		t.Fatalf("no %s job", job)
	}
	var b strings.Builder
	for _, s := range j.Steps {
		b.WriteString(s.Run)
		b.WriteString("\n")
	}
	return b.String()
}

func TestReleaseFirmwarePublishPassesFlashSetForSensorboard(t *testing.T) {
	script := releaseFirmwareJobRunScript(t, "publish")
	if !strings.Contains(script, "leaflab/sensorboard") {
		t.Error("publish job does not scope flash-set recording to leaflab/sensorboard")
	}
	if !strings.Contains(script, `--flash-set "$FLASH_SET_DIR"`) {
		t.Error("publish job does not pass the flash-set directory to firmware record")
	}
	if !strings.Contains(script, `FLASH_SET_DIR="$PWD/signed/flash_set"`) {
		t.Error("publish job does not use the signed artifact's flash_set directory")
	}
}

func TestReleaseFirmwarePublishRefusesMissingOrIncompleteFlashSet(t *testing.T) {
	script := releaseFirmwareJobRunScript(t, "publish")
	for _, want := range []string{
		`flash_set.json`,
		`bootloader partitions otadata app`,
		`refusing to record $APP without its USB flash set`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("publish job does not reject a missing or incomplete flash set (%q)", want)
		}
	}
	checkIdx := strings.Index(script, "flash_set.json")
	uploadIdx := strings.Index(script, "blob upload")
	recordIdx := strings.Index(script, "firmware record")
	if checkIdx < 0 || uploadIdx < 0 || recordIdx < 0 {
		t.Fatalf("expected flash-set check, blob upload and firmware record in publish script (found %d/%d/%d)", checkIdx, uploadIdx, recordIdx)
	}
	if checkIdx > uploadIdx {
		t.Error("publish job must validate the flash set before uploading anything to CAS")
	}
	if checkIdx > recordIdx {
		t.Error("publish job must validate the flash set before recording firmware")
	}
}

func TestReleaseFirmwarePublishRequiresCLIFlashSetSupport(t *testing.T) {
	script := releaseFirmwareJobRunScript(t, "publish")
	if !strings.Contains(script, `firmware record --help`) {
		t.Error("publish job does not probe the app-registry CLI for --flash-set support")
	}
	if !strings.Contains(script, `grep -F -- '--flash-set'`) {
		t.Error("publish job does not check the CLI for --flash-set")
	}
	if !strings.Contains(script, "RELEASE_TOOLS_FORCE_SOURCE") {
		t.Error("CLI-without---flash-set failure message does not explain how to get a current CLI")
	}
}

func TestReleaseFirmwareSignCarriesCompleteFlashSet(t *testing.T) {
	script := releaseFirmwareJobRunScript(t, "sign")
	if !strings.Contains(script, "cp unsigned/image.bin signed/flash_set/app.bin") {
		t.Error("sign job does not carry the unsigned app image into signed/flash_set/app.bin")
	}
}

func TestReleaseFirmwareFlashSetRecordFailureNeverReSigns(t *testing.T) {
	sign := releaseFirmwareJobRunScript(t, "sign")
	publish := releaseFirmwareJobRunScript(t, "publish")
	if strings.Contains(sign, "firmware record") {
		t.Error("sign job must not record firmware")
	}
	if strings.Contains(publish, "SIGN_COMMAND") || strings.Contains(publish, "ci_sign.py") {
		t.Error("publish job must not sign; a record failure is retried from the signed artifact")
	}
	if !strings.Contains(publish, "firmware record") {
		t.Error("publish job does not record firmware")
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

// publishRecordStep is the publish job step that uploads the image to CAS and
// records the firmware build.
type publishRecordStep struct {
	Run string            `yaml:"run"`
	Env map[string]string `yaml:"env"`
}

func loadPublishRecordStep(t *testing.T) publishRecordStep {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(githubDir(t), "workflows", "release-firmware.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []publishRecordStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatalf("parse release-firmware.yml: %v", err)
	}
	for _, s := range w.Jobs["publish"].Steps {
		if strings.Contains(s.Run, "firmware record") {
			return s
		}
	}
	t.Fatal("publish job has no step that records firmware")
	return publishRecordStep{}
}

// fakeAppRegistryCLI writes a stand-in app-registry binary that logs every
// invocation as one line in cli.log. CLI_HAS_FLASH_SET=1 makes its
// `firmware record --help` advertise --flash-set, as a current CLI does.
func fakeAppRegistryCLI(t *testing.T, dir string) {
	t.Helper()
	bin := filepath.Join(dir, "release-tools-bin", "tools", "app-registry")
	if err := os.MkdirAll(filepath.Dir(bin), 0755); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$CLI_LOG"
if [[ "$1" == "firmware" && "$2" == "record" && "$3" == "--help" ]]; then
  if [[ "${CLI_HAS_FLASH_SET:-}" == "1" ]]; then
    echo "      --flash-set string   Directory holding flash_set.json and its parts"
  else
    echo "      --trust-anchor-marker string   Optional opaque trust-anchor marker"
  fi
  exit 0
fi
if [[ "$1" == "blob" && "$2" == "upload" ]]; then
  echo '{"image_sha256":"sha256hex","image_size":3,"storage_key":"firmware/key"}'
  exit 0
fi
echo '{}'
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
}

// writeSignedArtifact lays out the signed/ directory the publish job downloads.
// parts lists the flash-set part binaries present; an empty parts slice leaves
// the flash_set directory absent entirely.
func writeSignedArtifact(t *testing.T, dir string, parts []string) {
	t.Helper()
	signed := filepath.Join(dir, "signed")
	if err := os.MkdirAll(signed, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(signed, "image.bin"), []byte("IMG"), 0644); err != nil {
		t.Fatal(err)
	}
	prov := `{"signature_digest":"sighex","key_slot_id":"0"}`
	if err := os.WriteFile(filepath.Join(signed, "provenance.json"), []byte(prov), 0644); err != nil {
		t.Fatal(err)
	}
	if len(parts) == 0 {
		return
	}
	setDir := filepath.Join(signed, "flash_set")
	if err := os.MkdirAll(setDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, part := range append([]string{"flash_set.json"}, parts...) {
		if err := os.WriteFile(filepath.Join(setDir, part), []byte("part"), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// runPublishRecordStep runs the real publish script in dir against the fake CLI.
func runPublishRecordStep(t *testing.T, dir, app, cliHasFlag string) (string, error) {
	t.Helper()
	step := loadPublishRecordStep(t)
	for _, key := range []string{"APP", "BUILD_NUMBER", "GIT_COMMIT", "HARDWARE_TARGET", "STORAGE_BUCKET", "WORKFLOW_RUN_ID"} {
		if _, ok := step.Env[key]; !ok {
			t.Fatalf("publish record step no longer sets env %s; update the flash-set test", key)
		}
	}
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", step.Run)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + dir,
		"CLI_LOG=" + filepath.Join(dir, "cli.log"),
		"CLI_HAS_FLASH_SET=" + cliHasFlag,
		"APP=" + app,
		"BUILD_NUMBER=1002003",
		"GIT_COMMIT=abcdef1234567",
		"HARDWARE_TARGET=esp32",
		"STORAGE_BUCKET=test-bucket",
		"WORKFLOW_RUN_ID=999",
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func readCLILog(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "cli.log"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

var completeFlashSetParts = []string{"bootloader.bin", "partitions.bin", "otadata.bin", "app.bin"}

func TestReleaseFirmwarePublishFlashSetRecordPassesDirectory(t *testing.T) {
	dir := t.TempDir()
	fakeAppRegistryCLI(t, dir)
	writeSignedArtifact(t, dir, completeFlashSetParts)
	out, err := runPublishRecordStep(t, dir, "leaflab/sensorboard", "1")
	if err != nil {
		t.Fatalf("publish script failed for sensorboard with a complete flash set: %v\n%s", err, out)
	}
	log := readCLILog(t, dir)
	var uploadIdx, recordIdx = -1, -1
	for i, line := range log {
		if strings.HasPrefix(line, "blob upload") && uploadIdx < 0 {
			uploadIdx = i
		}
		if strings.HasPrefix(line, "firmware record --owner") {
			recordIdx = i
		}
	}
	if uploadIdx < 0 || recordIdx < 0 {
		t.Fatalf("expected blob upload then firmware record, got %q", log)
	}
	if uploadIdx > recordIdx {
		t.Errorf("flash parts must be uploaded before record: %q", log)
	}
	want := "--flash-set " + filepath.Join(dir, "signed", "flash_set")
	if !strings.Contains(log[recordIdx], want) {
		t.Errorf("firmware record line %q does not pass %q", log[recordIdx], want)
	}
}

func TestReleaseFirmwarePublishFlashSetMissingFailsBeforeUpload(t *testing.T) {
	dir := t.TempDir()
	fakeAppRegistryCLI(t, dir)
	// No flash_set directory at all.
	writeSignedArtifact(t, dir, nil)
	out, err := runPublishRecordStep(t, dir, "leaflab/sensorboard", "1")
	if err == nil {
		t.Fatalf("publish script succeeded without a flash set:\n%s", out)
	}
	if !strings.Contains(out, "flash_set.json") {
		t.Errorf("failure message does not name flash_set.json: %s", out)
	}
	if log := readCLILog(t, dir); len(log) != 0 {
		t.Errorf("nothing may be uploaded or recorded without a flash set, CLI was called: %q", log)
	}
}

func TestReleaseFirmwarePublishFlashSetIncompleteFailsBeforeUpload(t *testing.T) {
	for _, missing := range completeFlashSetParts {
		t.Run("missing_"+missing, func(t *testing.T) {
			dir := t.TempDir()
			fakeAppRegistryCLI(t, dir)
			var parts []string
			for _, p := range completeFlashSetParts {
				if p != missing {
					parts = append(parts, p)
				}
			}
			writeSignedArtifact(t, dir, parts)
			out, err := runPublishRecordStep(t, dir, "leaflab/sensorboard", "1")
			if err == nil {
				t.Fatalf("publish script succeeded with %s missing:\n%s", missing, out)
			}
			if !strings.Contains(out, missing) {
				t.Errorf("failure message does not name the missing part %s: %s", missing, out)
			}
			if log := readCLILog(t, dir); len(log) != 0 {
				t.Errorf("nothing may be uploaded or recorded with an incomplete set, CLI was called: %q", log)
			}
		})
	}
}

func TestReleaseFirmwarePublishFlashSetOldCLIFailsClearly(t *testing.T) {
	dir := t.TempDir()
	fakeAppRegistryCLI(t, dir)
	writeSignedArtifact(t, dir, completeFlashSetParts)
	out, err := runPublishRecordStep(t, dir, "leaflab/sensorboard", "0")
	if err == nil {
		t.Fatalf("publish script succeeded with a CLI that has no --flash-set:\n%s", out)
	}
	if !strings.Contains(out, "RELEASE_TOOLS_FORCE_SOURCE") {
		t.Errorf("failure message does not say how to get a current CLI: %s", out)
	}
	for _, line := range readCLILog(t, dir) {
		if strings.HasPrefix(line, "blob upload") || strings.HasPrefix(line, "firmware record --owner") {
			t.Errorf("an old CLI must fail before uploading or recording, saw %q", line)
		}
	}
}

func TestReleaseFirmwarePublishFlashSetScopedToSensorboard(t *testing.T) {
	dir := t.TempDir()
	fakeAppRegistryCLI(t, dir)
	// Another firmware app has no flash set; it must still record.
	writeSignedArtifact(t, dir, nil)
	out, err := runPublishRecordStep(t, dir, "demo/blink", "1")
	if err != nil {
		t.Fatalf("publish script failed for a non-sensorboard app without a flash set: %v\n%s", err, out)
	}
	log := readCLILog(t, dir)
	recorded := false
	for _, line := range log {
		if strings.HasPrefix(line, "firmware record --owner demo/blink") {
			recorded = true
			if strings.Contains(line, "--flash-set") {
				t.Errorf("non-sensorboard app was recorded with --flash-set: %q", line)
			}
		}
	}
	if !recorded {
		t.Errorf("publish script did not record demo/blink: %q", log)
	}
}
