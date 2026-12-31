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

func newFirmwareCmd() *cobra.Command {
	c := &cobra.Command{Use: "firmware", Short: "Signed firmware artifacts"}
	c.AddCommand(newFirmwareRecordCmd(), newFirmwareGetCmd(), newFirmwareListCmd(), newFirmwarePromoteCmd(), newFirmwareRollbackCmd(), newFirmwareDownloadCmd(), newFirmwareLatestCmd())
	return c
}

// flashSetManifest is flash_set.json inside a --flash-set directory: the chip
// and flash size the set was built for, and its parts with their offsets.
type flashSetManifest struct {
	Chip      string         `json:"chip"`
	FlashSize string         `json:"flash_size"`
	Parts     []flashSetPart `json:"parts"`
}

// flashSetPart is one part entry of flash_set.json.
type flashSetPart struct {
	Name   string `json:"name"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// requiredFlashSetParts is the complete set of names a flash set must carry.
var requiredFlashSetParts = []string{"bootloader", "partitions", "otadata", "app"}

// flashPartPath locates the binary for a named part inside a flash-set
// directory. Parts are <name>.bin; the unsigned app image is also accepted as
// app.bin or the sibling build output's image.bin.
func flashPartPath(dir, name string) (string, error) {
	if name == "app" {
		for _, candidate := range []string{
			filepath.Join(dir, "app.bin"),
			filepath.Join(dir, "image.bin"),
			filepath.Join(dir, "..", "image.bin"),
		} {
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
		}
	}
	p := filepath.Join(dir, name+".bin")
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("flash set part %q: %w", name, err)
	}
	return p, nil
}

// loadFlashSet reads flash_set.json and every part file, checking that the
// manifest is complete and that each part's size and sha256 match its bytes.
func loadFlashSet(dir string) (*flashSetManifest, map[string][]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "flash_set.json"))
	if err != nil {
		return nil, nil, fmt.Errorf("read flash_set.json: %w", err)
	}
	var m flashSetManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("parse flash_set.json: %w", err)
	}
	if m.Chip == "" {
		return nil, nil, fmt.Errorf("flash_set.json: chip is required")
	}
	if m.FlashSize == "" {
		return nil, nil, fmt.Errorf("flash_set.json: flash_size is required")
	}
	known := make(map[string]bool, len(requiredFlashSetParts))
	for _, n := range requiredFlashSetParts {
		known[n] = true
	}
	seen := make(map[string]bool, len(m.Parts))
	for _, p := range m.Parts {
		if !known[p.Name] {
			return nil, nil, fmt.Errorf("flash_set.json: unknown part %q", p.Name)
		}
		if seen[p.Name] {
			return nil, nil, fmt.Errorf("flash_set.json: duplicate part %q", p.Name)
		}
		seen[p.Name] = true
		if p.Offset < 0 {
			return nil, nil, fmt.Errorf("flash_set.json: part %q offset must be >= 0 (got %d)", p.Name, p.Offset)
		}
		if p.Size <= 0 {
			return nil, nil, fmt.Errorf("flash_set.json: part %q size must be positive (got %d)", p.Name, p.Size)
		}
		if p.SHA256 == "" {
			return nil, nil, fmt.Errorf("flash_set.json: part %q sha256 is required", p.Name)
		}
	}
	for _, name := range requiredFlashSetParts {
		if !seen[name] {
			return nil, nil, fmt.Errorf("flash_set.json: missing part %q", name)
		}
	}
	data := make(map[string][]byte, len(m.Parts))
	for i, p := range m.Parts {
		path, err := flashPartPath(dir, p.Name)
		if err != nil {
			return nil, nil, err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, fmt.Errorf("read flash part %q: %w", p.Name, err)
		}
		if int64(len(b)) != p.Size {
			return nil, nil, fmt.Errorf("flash part %q size %d does not match flash_set.json size %d", p.Name, len(b), p.Size)
		}
		sum := sha256.Sum256(b)
		got := hex.EncodeToString(sum[:])
		if !strings.EqualFold(got, p.SHA256) {
			return nil, nil, fmt.Errorf("flash part %q sha256 %s does not match flash_set.json sha256 %s", p.Name, got, p.SHA256)
		}
		m.Parts[i].SHA256 = got
		data[p.Name] = b
	}
	return &m, data, nil
}

// recordFirmwareFlashSet uploads every part in dir to CAS, then records the
// image with its complete flash set.
func recordFirmwareFlashSet(cmd *cobra.Command, rc *registryClient, req *pb.RecordFirmwareArtifactRequest, dir string) error {
	manifest, data, err := loadFlashSet(dir)
	if err != nil {
		return err
	}
	put := func(url string, d []byte) error { return putPresigned(cmd, url, d) }
	parts := make([]*pb.FirmwareFlashPart, 0, len(manifest.Parts))
	for _, p := range manifest.Parts {
		res, err := uploadFlashPartBlob(cmd.Context(), rc.Artifact, put, data[p.Name])
		if err != nil {
			return fmt.Errorf("upload flash part %q: %w", p.Name, err)
		}
		parts = append(parts, &pb.FirmwareFlashPart{
			Name:       p.Name,
			Offset:     p.Offset,
			Size:       p.Size,
			Sha256:     res.SHA256,
			StorageKey: res.StorageKey,
		})
	}
	req.Chip = manifest.Chip
	req.FlashSize = manifest.FlashSize
	req.FlashParts = parts
	resp, err := rc.Artifact.RecordFirmwareArtifact(cmd.Context(), req)
	if err != nil {
		return err
	}
	return printResponse(resp)
}

func newFirmwareRecordCmd() *cobra.Command {
	req := &pb.RecordFirmwareArtifactRequest{}
	var marker, flashSetDir string
	c := &cobra.Command{
		Use:   "record",
		Short: "Record a caller-signed firmware image and its provenance (firmware-publisher role)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("trust-anchor-marker") {
				req.TrustAnchorMarker = &marker
			}
			return withClient(cmd, func(rc *registryClient) error {
				if flashSetDir != "" {
					return recordFirmwareFlashSet(cmd, rc, req, flashSetDir)
				}
				resp, err := rc.Artifact.RecordFirmwareArtifact(cmd.Context(), req)
				if err != nil {
					return err
				}
				return printResponse(resp)
			})
		},
	}
	f := c.Flags()
	f.StringVar(&req.Owner, "owner", "", "App as <domain>/<app>")
	f.Int64Var(&req.BuildNumber, "build-number", 0, "Firmware build number")
	f.StringVar(&req.GitCommit, "git-commit", "", "Source commit")
	f.StringVar(&req.SignatureDigest, "signature-digest", "", "Digest of the caller-produced signature")
	f.StringVar(&req.KeySlotId, "key-slot-id", "", "Signing key slot")
	f.StringVar(&req.Channel, "channel", "", "Release channel (not dev)")
	f.StringVar(&req.HardwareTarget, "hardware-target", "", "Hardware target")
	f.Int64Var(&req.ImageSize, "image-size", 0, "Image size in bytes")
	f.StringVar(&marker, "trust-anchor-marker", "", "Optional opaque trust-anchor marker")
	f.StringVar(&req.ImageSha256, "image-sha256", "", "Bare-hex sha256 of the image")
	f.StringVar(&req.StorageBucket, "storage-bucket", "", "Bucket holding the CAS object")
	f.StringVar(&req.StorageKey, "storage-key", "", "CAS object key")
	f.StringVar(&req.WorkflowRunId, "workflow-run-id", "", "CI workflow run id linking the record to its release run")
	f.StringVar(&flashSetDir, "flash-set", "", "Directory holding flash_set.json and its parts")
	return c
}

func newFirmwareGetCmd() *cobra.Command {
	var owner, sha string
	var build int64
	c := &cobra.Command{
		Use:   "get",
		Short: "Show a firmware record by --owner and --build-number, or by --image-sha256",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			req := &pb.GetFirmwareArtifactRequest{}
			switch {
			case sha != "" && (owner != "" || build != 0):
				return fmt.Errorf("use either --image-sha256 or --owner with --build-number")
			case sha != "":
				req.Key = &pb.GetFirmwareArtifactRequest_ImageSha256{ImageSha256: sha}
			case owner != "" && build > 0:
				req.Key = &pb.GetFirmwareArtifactRequest_Build{Build: &pb.FirmwareBuildKey{Owner: owner, BuildNumber: build}}
			default:
				return fmt.Errorf("provide --image-sha256, or --owner with --build-number")
			}
			return withClient(cmd, func(rc *registryClient) error {
				resp, err := rc.Artifact.GetFirmwareArtifact(cmd.Context(), req)
				if err != nil {
					return err
				}
				return printResponse(resp)
			})
		},
	}
	f := c.Flags()
	f.StringVar(&owner, "owner", "", "App as <domain>/<app>")
	f.Int64Var(&build, "build-number", 0, "Firmware build number")
	f.StringVar(&sha, "image-sha256", "", "Bare-hex sha256 of the signed image")
	return c
}
