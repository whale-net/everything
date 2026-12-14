package cmd

import (
	"github.com/spf13/cobra"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

func newFirmwareCmd() *cobra.Command {
	c := &cobra.Command{Use: "firmware", Short: "Signed firmware artifacts"}
	c.AddCommand(newFirmwareRecordCmd())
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
	return c
}
