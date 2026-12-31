package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// Unsigned firmware outputs written by ExecuteBuildFirmware. Signing happens
// later in release-firmware.yml; nothing here reads a signing key or env.
const (
	firmwareImageName      = "image.bin"
	firmwareProvenanceName = "provenance.json"
	firmwareFlashSetDir    = "flash_set"
	firmwareFlashSetJSON   = "flash_set.json"
)

// FirmwareFlashSetPart is one part entry in flash_set.json.
type FirmwareFlashSetPart struct {
	Name   string `json:"name"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// FirmwareFlashSet is the manifest emitted by the <name>_flash_set target.
type FirmwareFlashSet struct {
	Chip      string                 `json:"chip"`
	FlashSize string                 `json:"flash_size"`
	Parts     []FirmwareFlashSetPart `json:"parts"`
}

// firmwareFlashSetPartNames lists the parts a complete USB flash set carries.
var firmwareFlashSetPartNames = []string{"bootloader", "partitions", "otadata", "app"}

// BuildFirmwareParams configures ExecuteBuildFirmware.
type BuildFirmwareParams struct {
	App           AppMetadata
	BuildNumber   uint32
	OutputDir     string
	Bazel         BazelRunner
	WorkspaceRoot string
}

// firmwareBaseTarget returns the esp32_firmware macro name for a firmware app
// (e.g. "sensorboard" for ":sensorboard_provenance").
func firmwareBaseTarget(meta AppMetadata) string {
	name := meta.Name
	if idx := strings.Index(meta.BinaryTarget, ":"); idx >= 0 {
		name = meta.BinaryTarget[idx+1:]
	}
	for _, suf := range []string{"_provenance", "_merged_bin", "_bin"} {
		if strings.HasSuffix(name, suf) {
			return strings.TrimSuffix(name, suf)
		}
	}
	return name
}

// ExecuteBuildFirmware builds the unsigned firmware image with the planned
// build number compiled in, and writes image.bin and a provenance sidecar
// (build_number == BuildNumber) to OutputDir.
func ExecuteBuildFirmware(p BuildFirmwareParams) error {
	if determineArtifactKind(p.App) != pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE {
		return fmt.Errorf("%s is not a firmware app", p.App.FullName())
	}
	if p.BuildNumber == 0 {
		return fmt.Errorf("build number must be a positive u32")
	}
	if p.OutputDir == "" || p.WorkspaceRoot == "" || p.Bazel == nil {
		return fmt.Errorf("output dir, workspace root and bazel runner are required")
	}

	pkg := appBazelPkg(p.App)
	base := firmwareBaseTarget(p.App)
	binTarget := fmt.Sprintf("//%s:%s_bin", pkg, base)
	provTarget := fmt.Sprintf("//%s:%s_provenance", pkg, base)
	flashSetTarget := fmt.Sprintf("//%s:%s_flash_set", pkg, base)

	// Same override the dev OTA path uses: undefine the macro's static value, then set B.
	if _, err := bazelRunToDisk(p.Bazel, "build", "--config=esp32",
		"--copt=-UFIRMWARE_BUILD_NUMBER",
		fmt.Sprintf("--copt=-DFIRMWARE_BUILD_NUMBER=%d", p.BuildNumber),
		binTarget, provTarget, flashSetTarget); err != nil {
		return fmt.Errorf("bazel build %s %s %s: %w", binTarget, provTarget, flashSetTarget, err)
	}

	binDir := filepath.Join(p.WorkspaceRoot, "bazel-bin", pkg)
	img, err := os.ReadFile(filepath.Join(binDir, base+".bin"))
	if err != nil {
		return fmt.Errorf("read built image: %w", err)
	}
	provRaw, err := os.ReadFile(filepath.Join(binDir, base+".provenance.json"))
	if err != nil {
		return fmt.Errorf("read provenance: %w", err)
	}
	prov, err := withBuildNumber(provRaw, p.BuildNumber, p.App.HardwareTarget)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(p.OutputDir, 0755); err != nil {
		return fmt.Errorf("create output dir %s: %w", p.OutputDir, err)
	}
	if err := os.WriteFile(filepath.Join(p.OutputDir, firmwareImageName), img, 0644); err != nil {
		return err
	}
	if err := copyFlashSet(filepath.Join(binDir, base+"_flash_set"), p.OutputDir, img); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.OutputDir, firmwareProvenanceName), prov, 0644)
}

// copyFlashSet copies the generated flash set into OutputDir/flash_set after
// checking every part exists and the app digest matches the build-numbered image.
func copyFlashSet(flashSetDir, outputDir string, image []byte) error {
	raw, err := os.ReadFile(filepath.Join(flashSetDir, firmwareFlashSetJSON))
	if err != nil {
		return fmt.Errorf("read flash set manifest: %w", err)
	}
	var manifest FirmwareFlashSet
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return fmt.Errorf("parse flash set manifest: %w", err)
	}
	if manifest.Chip == "" || manifest.FlashSize == "" {
		return fmt.Errorf("flash set manifest missing chip or flash_size")
	}

	parts := map[string]FirmwareFlashSetPart{}
	for _, part := range manifest.Parts {
		if part.Name == "identity" {
			return fmt.Errorf("flash set must never include the identity partition")
		}
		if _, dup := parts[part.Name]; dup {
			return fmt.Errorf("flash set has duplicate part %q", part.Name)
		}
		parts[part.Name] = part
	}
	for _, name := range firmwareFlashSetPartNames {
		if _, ok := parts[name]; !ok {
			return fmt.Errorf("flash set is incomplete: missing %s", name)
		}
	}
	if len(parts) != len(firmwareFlashSetPartNames) {
		return fmt.Errorf("flash set has %d parts, want %d", len(parts), len(firmwareFlashSetPartNames))
	}

	app := parts["app"]
	if app.Size != int64(len(image)) {
		return fmt.Errorf("flash set app size %d does not match image.bin size %d", app.Size, len(image))
	}
	wantApp := sha256Hex(image)
	if app.SHA256 != wantApp {
		return fmt.Errorf("flash set app sha256 %s does not match built image %s", app.SHA256, wantApp)
	}

	srcByPart := map[string]string{}
	for _, name := range firmwareFlashSetPartNames {
		if name == "app" {
			continue
		}
		part := parts[name]
		src := filepath.Join(flashSetDir, name+".bin")
		data, err := os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("flash set part %s missing: %w", name, err)
		}
		if part.Size != int64(len(data)) {
			return fmt.Errorf("flash set part %s size %d does not match manifest %d", name, len(data), part.Size)
		}
		if got := sha256Hex(data); part.SHA256 != got {
			return fmt.Errorf("flash set part %s sha256 %s does not match manifest %s", name, got, part.SHA256)
		}
		srcByPart[name] = src
	}

	dstDir := filepath.Join(outputDir, firmwareFlashSetDir)
	if err := os.RemoveAll(dstDir); err != nil {
		return fmt.Errorf("reset flash set dir: %w", err)
	}
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return fmt.Errorf("create flash set dir: %w", err)
	}
	for _, name := range firmwareFlashSetPartNames {
		if name == "app" {
			continue
		}
		if err := copyFlashSetFile(srcByPart[name], filepath.Join(dstDir, name+".bin")); err != nil {
			return fmt.Errorf("copy flash set part %s: %w", name, err)
		}
	}
	return os.WriteFile(filepath.Join(dstDir, firmwareFlashSetJSON), raw, 0644)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func copyFlashSetFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}

// withBuildNumber sets build_number in the sidecar JSON (the BUILD-time value
// is static) and checks its hardware_target matches the app's declared one.
func withBuildNumber(raw []byte, n uint32, hardwareTarget string) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse provenance: %w", err)
	}
	if got, _ := doc["hardware_target"].(string); hardwareTarget != "" && got != hardwareTarget {
		return nil, fmt.Errorf("provenance hardware_target %q does not match app hardware_target %q", got, hardwareTarget)
	}
	doc["build_number"] = n
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func newBuildFirmwareCmd() *cobra.Command {
	var (
		domain, app, outputDir string
		buildNumber            uint32
	)
	cmd := &cobra.Command{
		Use:   "build-firmware",
		Short: "Build unsigned firmware with a planned build number baked in; write image.bin and provenance.json",
		Long: "build-firmware builds a firmware app under the esp32 Bazel config with the planned build " +
			"number compiled into the image and writes the unsigned image.bin plus the provenance sidecar. " +
			"It never reads a signing key; signing is done by release-firmware.yml.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			workspaceRoot, err := defaultWorkspaceRoot()
			if err != nil {
				return fmt.Errorf("workspace root: %w", err)
			}
			apps, err := ListAllApps(defaultBazel, defaultFS, workspaceRoot)
			if err != nil {
				return fmt.Errorf("list all apps: %w", err)
			}
			matched, err := findAppByDomainAndName(domain, app, apps)
			if err != nil {
				return err
			}
			if err := ExecuteBuildFirmware(BuildFirmwareParams{
				App: *matched, BuildNumber: buildNumber, OutputDir: outputDir,
				Bazel: defaultBazel, WorkspaceRoot: workspaceRoot,
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Built %s firmware build %d into %s\n", matched.FullName(), buildNumber, outputDir)
			return nil
		},
	}
	cmd.Flags().StringVar(&domain, "domain", "", "Application domain")
	cmd.Flags().StringVar(&app, "app", "", "Firmware application name")
	cmd.Flags().Uint32Var(&buildNumber, "build-number", 0, "Planned build number to bake into the image")
	cmd.Flags().StringVar(&outputDir, "output-dir", "/tmp/build-manifest/firmware", "Directory to write image.bin and provenance.json to")
	_ = cmd.MarkFlagRequired("domain")
	_ = cmd.MarkFlagRequired("app")
	_ = cmd.MarkFlagRequired("build-number")
	return cmd
}
