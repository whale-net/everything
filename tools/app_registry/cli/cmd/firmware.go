package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

func newFirmwareCmd() *cobra.Command {
	c := &cobra.Command{Use: "firmware", Short: "Signed firmware artifacts"}
	c.AddCommand(newFirmwareRecordCmd(), newFirmwareGetCmd(), newFirmwareListCmd())
	return c
}

func newFirmwareRecordCmd() *cobra.Command {
	req := &pb.RecordFirmwareArtifactRequest{}
	var marker string
	c := &cobra.Command{
		Use:   "record",
		Short: "Record a caller-signed firmware image and its provenance (firmware-publisher role)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("trust-anchor-marker") {
				req.TrustAnchorMarker = &marker
			}
			return withClient(cmd, func(rc *registryClient) error {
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

func newFirmwareListCmd() *cobra.Command {
	req := &pb.ListFirmwareArtifactsRequest{}
	c := &cobra.Command{
		Use:   "list",
		Short: "List firmware records of an app after a build number, ascending",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd, func(rc *registryClient) error {
				resp, err := rc.Artifact.ListFirmwareArtifacts(cmd.Context(), req)
				if err != nil {
					return err
				}
				return printResponse(resp)
			})
		},
	}
	f := c.Flags()
	f.StringVar(&req.Owner, "owner", "", "App as <domain>/<app>")
	f.Int64Var(&req.AfterBuildNumber, "after-build-number", 0, "Return builds numbered above this")
	f.Int32Var(&req.PageSize, "page-size", 0, "Page size (default 50)")
	f.StringVar(&req.PageToken, "page-token", "", "Continuation token")
	return c
}
