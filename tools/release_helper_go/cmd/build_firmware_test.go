package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
)

// firmwareBazel records invocations and stages the build outputs under bazel-bin.
type firmwareBazel struct {
	root string
	args [][]string
}

func (f *firmwareBazel) Run(args ...string) (string, error) {
	f.args = append(f.args, args)
	dir := filepath.Join(f.root, "bazel-bin", "leaflab/sensorboard")
	_ = os.MkdirAll(dir, 0755)
	_ = os.WriteFile(filepath.Join(dir, "sensorboard.bin"), []byte("IMG"), 0644)
	// BUILD-time static value (0) must be overridden by the planned number.
	_ = os.WriteFile(filepath.Join(dir, "sensorboard.provenance.json"),
		[]byte(`{"build_number":0,"hardware_target":"esp32-elegoo","key_slots":[],"trust_anchor_marker":"m"}`), 0644)
	return "", nil
}

func testFirmwareApp() AppMetadata {
	return AppMetadata{
		AppManifest: &appmetapb.AppManifest{
			Name: "sensorboard", Domain: "leaflab", AppType: "firmware",
			BinaryTarget: ":sensorboard_provenance", HardwareTarget: "esp32-elegoo",
		},
		BazelTarget: "//leaflab/sensorboard:sensorboard",
	}
}

func TestExecuteBuildFirmwareBakesNumberAndEmitsArtifacts(t *testing.T) {
	t.Setenv("FIRMWARE_SIGN_COMMAND", "SECRET-CMD")
	t.Setenv("FIRMWARE_SIGNING_KEY", "SECRET-KEY")
	root, out := t.TempDir(), filepath.Join(t.TempDir(), "fw")
	bz := &firmwareBazel{root: root}
	err := ExecuteBuildFirmware(BuildFirmwareParams{App: testFirmwareApp(), BuildNumber: 1002003, OutputDir: out, Bazel: bz, WorkspaceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"build", "--config=ci-images", "--config=esp32", "--copt=-UFIRMWARE_BUILD_NUMBER",
		"--copt=-DFIRMWARE_BUILD_NUMBER=1002003", "//leaflab/sensorboard:sensorboard_bin", "//leaflab/sensorboard:sensorboard_provenance"}
	if len(bz.args) != 1 || !reflect.DeepEqual(bz.args[0], want) {
		t.Fatalf("bazel args = %v, want %v", bz.args, want)
	}
	raw, err := os.ReadFile(filepath.Join(out, "provenance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		BuildNumber uint32 `json:"build_number"`
		Marker      string `json:"trust_anchor_marker"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.BuildNumber != 1002003 || doc.Marker != "m" {
		t.Errorf("sidecar = %+v, want build_number 1002003 and marker preserved", doc)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "image.bin")); string(b) != "IMG" {
		t.Errorf("image.bin = %q", b)
	}
	entries, _ := os.ReadDir(out)
	if len(entries) != 2 {
		t.Errorf("output dir has %d files, want only image.bin and provenance.json", len(entries))
	}
	// No signing env/key may reach bazel args or outputs.
	all := strings.Join(bz.args[0], " ") + string(raw)
	if strings.Contains(all, "SECRET") {
		t.Error("signing env leaked into build inputs or outputs")
	}
}

func TestExecuteBuildFirmwareRejectsHardwareTargetMismatch(t *testing.T) {
	root := t.TempDir()
	app := testFirmwareApp()
	app.HardwareTarget = "other-board"
	err := ExecuteBuildFirmware(BuildFirmwareParams{App: app, BuildNumber: 1, OutputDir: t.TempDir(), Bazel: &firmwareBazel{root: root}, WorkspaceRoot: root})
	if err == nil || !strings.Contains(err.Error(), "hardware_target") {
		t.Fatalf("err = %v, want hardware_target mismatch", err)
	}
}

func TestExecuteBuildFirmwareRejectsNonFirmwareAndZero(t *testing.T) {
	root := t.TempDir()
	img := testFirmwareApp()
	img.AppType = "image"
	p := BuildFirmwareParams{App: img, BuildNumber: 1, OutputDir: t.TempDir(), Bazel: &firmwareBazel{root: root}, WorkspaceRoot: root}
	if ExecuteBuildFirmware(p) == nil {
		t.Error("image app accepted")
	}
	p.App, p.BuildNumber = testFirmwareApp(), 0
	if ExecuteBuildFirmware(p) == nil {
		t.Error("build number 0 accepted")
	}
}
