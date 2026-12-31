package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
)

const testImage = "IMG"

func testSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func testImageForBuild(n uint32) string {
	return fmt.Sprintf("%s@%d", testImage, n)
}

// firmwareBazel records invocations and stages the build outputs under bazel-bin.
type firmwareBazel struct {
	root       string
	args       [][]string
	flashSet   string
	imageBytes string
	omitFile   string
}

func (f *firmwareBazel) Run(args ...string) (string, error) {
	f.args = append(f.args, args)
	dir := filepath.Join(f.root, "bazel-bin", "leaflab/sensorboard")
	_ = os.MkdirAll(dir, 0755)
	// Mirror the build-number copt: the image bytes carry the planned number.
	image := testImage
	for _, a := range args {
		if strings.HasPrefix(a, "--copt=-DFIRMWARE_BUILD_NUMBER=") {
			image = testImage + "@" + strings.TrimPrefix(a, "--copt=-DFIRMWARE_BUILD_NUMBER=")
		}
	}
	if f.imageBytes != "" {
		image = f.imageBytes
	}
	_ = os.WriteFile(filepath.Join(dir, "sensorboard.bin"), []byte(image), 0644)
	// BUILD-time static value (0) must be overridden by the planned number.
	_ = os.WriteFile(filepath.Join(dir, "sensorboard.provenance.json"),
		[]byte(`{"build_number":0,"hardware_target":"esp32-elegoo","key_slots":[],"trust_anchor_marker":"m"}`), 0644)

	flashSet := `{
  "chip": "esp32",
  "flash_size": "4MB",
  "parts": [
    {"name": "bootloader", "offset": 4096, "size": 3, "sha256": "` + testSHA256("BOO") + `"},
    {"name": "partitions", "offset": 32768, "size": 3, "sha256": "` + testSHA256("PAR") + `"},
    {"name": "otadata", "offset": 57344, "size": 3, "sha256": "` + testSHA256("OTA") + `"},
    {"name": "app", "offset": 65536, "size": ` + fmt.Sprint(len(image)) + `, "sha256": "` + testSHA256(image) + `"}
  ]
}`
	if f.flashSet != "" {
		flashSet = f.flashSet
	}
	setDir := filepath.Join(dir, "sensorboard_flash_set")
	_ = os.RemoveAll(setDir)
	_ = os.MkdirAll(setDir, 0755)
	_ = os.WriteFile(filepath.Join(setDir, "bootloader.bin"), []byte("BOO"), 0644)
	_ = os.WriteFile(filepath.Join(setDir, "partitions.bin"), []byte("PAR"), 0644)
	_ = os.WriteFile(filepath.Join(setDir, "otadata.bin"), []byte("OTA"), 0644)
	_ = os.WriteFile(filepath.Join(setDir, "flash_set.json"), []byte(flashSet), 0644)
	if f.omitFile != "" {
		_ = os.Remove(filepath.Join(setDir, f.omitFile))
	}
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
		"--copt=-DFIRMWARE_BUILD_NUMBER=1002003", "//leaflab/sensorboard:sensorboard_bin", "//leaflab/sensorboard:sensorboard_provenance", "//leaflab/sensorboard:sensorboard_flash_set"}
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
	builtImage := []byte(testImageForBuild(1002003))
	if b, _ := os.ReadFile(filepath.Join(out, "image.bin")); string(b) != string(builtImage) {
		t.Errorf("image.bin = %q, want %q", b, builtImage)
	}
	entries, _ := os.ReadDir(out)
	if len(entries) != 3 {
		t.Errorf("output dir has %d files, want image.bin, provenance.json and flash_set", len(entries))
	}
	for _, name := range []string{"bootloader.bin", "partitions.bin", "otadata.bin", "flash_set.json"} {
		if _, err := os.Stat(filepath.Join(out, "flash_set", name)); err != nil {
			t.Errorf("flash set output missing %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "flash_set", "app.bin")); !os.IsNotExist(err) {
		t.Errorf("flash set must not duplicate app.bin; stat err = %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "flash_set", "bootloader.bin")); string(b) != "BOO" {
		t.Errorf("bootloader.bin = %q, want BOO", b)
	}
	rawManifest, err := os.ReadFile(filepath.Join(out, "flash_set", "flash_set.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest FirmwareFlashSet
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Chip != "esp32" || manifest.FlashSize != "4MB" || len(manifest.Parts) != 4 {
		t.Errorf("manifest = %+v, want chip esp32, 4MB, 4 parts", manifest)
	}
	for _, part := range manifest.Parts {
		if part.Name != "app" {
			continue
		}
		if part.Size != int64(len(builtImage)) {
			t.Errorf("app size = %d, want %d", part.Size, len(builtImage))
		}
		if part.SHA256 != testSHA256(string(builtImage)) {
			t.Errorf("app sha256 = %s, want digest of build-numbered image %s", part.SHA256, testSHA256(string(builtImage)))
		}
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

func TestExecuteBuildFirmwareRejectsInvalidFlashSet(t *testing.T) {
	baseParts := `{"name": "bootloader", "offset": 4096, "size": 3, "sha256": "` + testSHA256("BOO") + `"},
    {"name": "partitions", "offset": 32768, "size": 3, "sha256": "` + testSHA256("PAR") + `"},
    {"name": "otadata", "offset": 57344, "size": 3, "sha256": "` + testSHA256("OTA") + `"}`
	appSize := fmt.Sprint(len(testImageForBuild(1)))
	fullApp := `{"name": "app", "offset": 65536, "size": ` + appSize + `, "sha256": "` + testSHA256(testImageForBuild(1)) + `"}`

	incomplete := `{"chip": "esp32", "flash_size": "4MB", "parts": [` + baseParts + `]}`
	identity := `{"chip": "esp32", "flash_size": "4MB", "parts": [` + baseParts + `, {"name": "identity", "offset": 3997696, "size": 3, "sha256": "x"}, ` + fullApp + `]}`
	wrongDigest := `{"chip": "esp32", "flash_size": "4MB", "parts": [` + baseParts + `, {"name": "app", "offset": 65536, "size": ` + appSize + `, "sha256": "` + testSHA256("OTHER") + `"}]}`
	wrongPartDigest := `{"chip": "esp32", "flash_size": "4MB", "parts": [{"name": "bootloader", "offset": 4096, "size": 3, "sha256": "` + testSHA256("NOT-BOO") + `"},
    {"name": "partitions", "offset": 32768, "size": 3, "sha256": "` + testSHA256("PAR") + `"},
    {"name": "otadata", "offset": 57344, "size": 3, "sha256": "` + testSHA256("OTA") + `"}, ` + fullApp + `]}`
	duplicatePart := `{"chip": "esp32", "flash_size": "4MB", "parts": [` + baseParts + `, {"name": "otadata", "offset": 57344, "size": 3, "sha256": "` + testSHA256("OTA") + `"}, ` + fullApp + `]}`
	for name, manifest := range map[string]string{
		"missing part":      incomplete,
		"identity part":     identity,
		"wrong app digest":  wrongDigest,
		"wrong part digest": wrongPartDigest,
		"duplicate part":    duplicatePart,
	} {
		root := t.TempDir()
		bz := &firmwareBazel{root: root, flashSet: manifest}
		err := ExecuteBuildFirmware(BuildFirmwareParams{App: testFirmwareApp(), BuildNumber: 1, OutputDir: t.TempDir(), Bazel: bz, WorkspaceRoot: root})
		if err == nil {
			t.Errorf("%s: flash set accepted", name)
		}
	}
}

func TestExecuteBuildFirmwareRejectsMissingFlashSetFile(t *testing.T) {
	for _, missing := range []string{"bootloader.bin", "otadata.bin"} {
		root := t.TempDir()
		bz := &firmwareBazel{root: root, omitFile: missing}
		err := ExecuteBuildFirmware(BuildFirmwareParams{App: testFirmwareApp(), BuildNumber: 1, OutputDir: t.TempDir(), Bazel: bz, WorkspaceRoot: root})
		if err == nil {
			t.Errorf("missing %s: flash set accepted", missing)
			continue
		}
		part := strings.TrimSuffix(missing, ".bin")
		if !strings.Contains(err.Error(), part) {
			t.Errorf("missing %s: error %q does not name the part", missing, err)
		}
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
