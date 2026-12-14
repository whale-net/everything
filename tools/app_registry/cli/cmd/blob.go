package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

func newBlobCmd() *cobra.Command {
	c := &cobra.Command{Use: "blob", Short: "Registry-brokered content-addressed blob storage"}
	c.AddCommand(newBlobUploadCmd())
	return c
}

// newBlobUploadCmd uploads a file via the presigned-PUT broker: request,
// PUT (skipped when the blob already exists), commit. Idempotent, so a
// re-run after a later failure repeats no work. Prints digest and CAS key.
func newBlobUploadCmd() *cobra.Command {
	var file, mediaKind string
	c := &cobra.Command{
		Use:   "upload",
		Short: "Upload a file to content-addressed storage and print its digest and key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			hexSum := hex.EncodeToString(sum[:])
			digest := "sha256:" + hexSum
			return withClient(cmd, func(rc *registryClient) error {
				req, err := rc.Artifact.RequestBlobUpload(cmd.Context(), &pb.RequestBlobUploadRequest{
					Digest: digest, Size: int64(len(data)), MediaKind: mediaKind,
				})
				if err != nil {
					return err
				}
				if !req.Exists {
					if err := putPresigned(cmd, req.UploadUrl, data); err != nil {
						return err
					}
					if _, err := rc.Artifact.CommitBlobUpload(cmd.Context(), &pb.CommitBlobUploadRequest{
						Digest: digest, Size: int64(len(data)), MediaKind: mediaKind,
					}); err != nil {
						return err
					}
				}
				fmt.Fprintf(cmd.OutOrStdout(), "{\"image_sha256\":%q,\"image_size\":%d,\"storage_key\":%q,\"already_stored\":%t}\n",
					hexSum, len(data), "blobs/sha256/"+hexSum, req.Exists)
				return nil
			})
		},
	}
	f := c.Flags()
	f.StringVar(&file, "file", "", "File to upload")
	f.StringVar(&mediaKind, "media-kind", "", "Blob media kind")
	_ = c.MarkFlagRequired("file")
	return c
}

func putPresigned(cmd *cobra.Command, url string, data []byte) error {
	r, err := http.NewRequestWithContext(cmd.Context(), http.MethodPut, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("presigned PUT failed: %s: %s", resp.Status, b)
	}
	return nil
}
