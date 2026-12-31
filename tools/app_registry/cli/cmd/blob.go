package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc"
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
			return withClient(cmd, func(rc *registryClient) error {
				put := func(url string, d []byte) error { return putPresigned(cmd, url, d) }
				res, err := uploadBlob(cmd.Context(), rc.Artifact, put, data, mediaKind)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "{\"image_sha256\":%q,\"image_size\":%d,\"storage_key\":%q,\"already_stored\":%t}\n",
					res.SHA256, res.Size, res.StorageKey, res.AlreadyStored)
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

type blobBroker interface {
	RequestBlobUpload(context.Context, *pb.RequestBlobUploadRequest, ...grpc.CallOption) (*pb.RequestBlobUploadResponse, error)
	CommitBlobUpload(context.Context, *pb.CommitBlobUploadRequest, ...grpc.CallOption) (*pb.CommitBlobUploadResponse, error)
}

type blobResult struct {
	SHA256, StorageKey string
	Size               int64
	AlreadyStored      bool
}

// uploadBlob requests, PUTs and commits data; when the registry already holds
// the blob it skips the PUT and commit, so a re-run does no upload work.
func uploadBlob(ctx context.Context, b blobBroker, put func(url string, data []byte) error, data []byte, mediaKind string) (blobResult, error) {
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	digest := "sha256:" + hexSum
	size := int64(len(data))
	req, err := b.RequestBlobUpload(ctx, &pb.RequestBlobUploadRequest{Digest: digest, Size: size, MediaKind: mediaKind})
	if err != nil {
		return blobResult{}, err
	}
	if !req.Exists {
		if err := put(req.UploadUrl, data); err != nil {
			return blobResult{}, err
		}
		if _, err := b.CommitBlobUpload(ctx, &pb.CommitBlobUploadRequest{Digest: digest, Size: size, MediaKind: mediaKind}); err != nil {
			return blobResult{}, err
		}
	}
	return blobResult{SHA256: hexSum, Size: size, StorageKey: "blobs/sha256/" + hexSum, AlreadyStored: req.Exists}, nil
}

// firmwareFlashPartMediaKind is the blob media kind of one flash-set part.
const firmwareFlashPartMediaKind = "firmware-flash-part"

// uploadFlashPartBlob uploads one flash-set part to CAS, reusing the signed
// image's broker flow; its StorageKey becomes the part's storage_key.
func uploadFlashPartBlob(ctx context.Context, b blobBroker, put func(url string, data []byte) error, data []byte) (blobResult, error) {
	return uploadBlob(ctx, b, put, data, firmwareFlashPartMediaKind)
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
