package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/whale-net/everything/tools/app_registry/apierrors"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeBlobStore struct {
	objects map[string][]byte
	presign int
	ttl     time.Duration
}

func (f *fakeBlobStore) PresignPut(_ context.Context, key string, _ int64, ttl time.Duration) (string, error) {
	f.presign++
	f.ttl = ttl
	return fmt.Sprintf("https://store/%s?n=%d", key, f.presign), nil
}
func (f *fakeBlobStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	b, ok := f.objects[key]
	if !ok {
		return nil, fmt.Errorf("missing")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (f *fakeBlobStore) Delete(_ context.Context, key string) error {
	delete(f.objects, key)
	return nil
}
func (f *fakeBlobStore) IsNotFound(error) bool { return true }

func digestOf(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

func blobFixture(t *testing.T) (*binaryReadFixture, *fakeBlobStore) {
	f := newBinaryReadFixture(t)
	st := &fakeBlobStore{objects: map[string][]byte{}}
	WithBlobStore(st)(f.srv)
	return f, st
}

func TestBlobUpload_RequestFreshURLEachCall(t *testing.T) {
	f, st := blobFixture(t)
	d := digestOf([]byte("x"))
	a, err := f.srv.RequestBlobUpload(authedCtx(), &pb.RequestBlobUploadRequest{Digest: d, Size: 1})
	if err != nil || a.Exists || a.UploadUrl == "" {
		t.Fatalf("first: %v %v", a, err)
	}
	b, _ := f.srv.RequestBlobUpload(authedCtx(), &pb.RequestBlobUploadRequest{Digest: d, Size: 1})
	if a.UploadUrl == b.UploadUrl {
		t.Fatalf("retry must return a fresh URL")
	}
	if st.ttl != 60*time.Minute {
		t.Fatalf("ttl = %v", st.ttl)
	}
}

func TestBlobUpload_MalformedDigestRejected(t *testing.T) {
	f, _ := blobFixture(t)
	for _, d := range []string{"", "sha256:ABC", "md5:" + hex.EncodeToString(make([]byte, 32)), "sha256:" + string(bytes.Repeat([]byte("A"), 64))} {
		_, err := f.srv.RequestBlobUpload(authedCtx(), &pb.RequestBlobUploadRequest{Digest: d, Size: 1})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("digest %q: %v", d, err)
		}
	}
}

func TestBlobUpload_CommitDedupAndIdempotentRefs(t *testing.T) {
	f, st := blobFixture(t)
	data := []byte("hello")
	d := digestOf(data)
	key, _ := repository.CASKey(d)
	st.objects[key] = data
	if _, err := f.srv.CommitBlobUpload(authedCtx(), &pb.CommitBlobUploadRequest{Digest: d, Size: 5, MediaKind: "binary"}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	resp, err := f.srv.RequestBlobUpload(authedCtx(), &pb.RequestBlobUploadRequest{Digest: d, Size: 5})
	if err != nil || !resp.Exists || resp.UploadUrl != "" {
		t.Fatalf("dedup: %v %v", resp, err)
	}
	if st.presign != 0 {
		t.Fatalf("dedup must not presign")
	}

	f.publish(t, "alpha-tool", "v1.0.0", []*pb.BinaryPlatform{plat("linux", "amd64", "s", "k")})
	arts, _ := f.repo.Artifacts().ListBinaryArtifactsByApp(context.Background(), "alpha", "tool")
	id := arts[0].Artifact.ArtifactID
	req := &pb.SetArtifactVersionBlobsRequest{ArtifactId: id, Refs: []*pb.ArtifactBlobRef{{Role: "linux_amd64", Digest: d}, {Role: "checksums.txt", Digest: d}}}
	for i := 0; i < 2; i++ {
		if _, err := f.srv.SetArtifactVersionBlobs(authedCtx(), req); err != nil {
			t.Fatalf("set #%d: %v", i, err)
		}
	}
	refs, _ := f.repo.Artifacts().ListVersionBlobRefs(context.Background(), id)
	if len(refs) != 2 {
		t.Fatalf("refs = %v", refs)
	}
}

func TestBlobUpload_CommitMismatchDeletesObject(t *testing.T) {
	for name, size := range map[string]int64{"digest": 5, "size": 4} {
		t.Run(name, func(t *testing.T) {
			f, st := blobFixture(t)
			data := []byte("hello")
			d := digestOf(data)
			if name == "digest" {
				d = digestOf([]byte("other"))
			}
			key, _ := repository.CASKey(d)
			st.objects[key] = data
			_, err := f.srv.CommitBlobUpload(authedCtx(), &pb.CommitBlobUploadRequest{Digest: d, Size: size})
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("err = %v", err)
			}
			var reason string
			for _, det := range status.Convert(err).Details() {
				if ei, ok := det.(*errdetails.ErrorInfo); ok {
					reason = ei.Reason
				}
			}
			if reason != apierrors.ReasonDigestMismatch {
				t.Fatalf("reason = %q", reason)
			}
			if _, ok := st.objects[key]; ok {
				t.Fatalf("object not deleted")
			}
			if _, err := f.repo.Artifacts().GetBlob(context.Background(), d); err == nil {
				t.Fatalf("blob row recorded on mismatch")
			}
		})
	}
}

// The firmware-publisher role may broker blob uploads but not other writes;
// roles without upload access are refused.
func TestBlobUpload_RoleAllowList(t *testing.T) {
	f, st := blobFixture(t)
	data := []byte("img")
	d := digestOf(data)
	key, _ := repository.CASKey(d)
	st.objects[key] = data
	pub := ctxWithRoles(auth.RoleFirmwarePublisher)
	if _, err := f.srv.RequestBlobUpload(pub, &pb.RequestBlobUploadRequest{Digest: d, Size: 3}); err != nil {
		t.Fatalf("publisher request: %v", err)
	}
	if _, err := f.srv.CommitBlobUpload(pub, &pb.CommitBlobUploadRequest{Digest: d, Size: 3, MediaKind: "firmware"}); err != nil {
		t.Fatalf("publisher commit: %v", err)
	}
	if _, err := f.srv.SetArtifactVersionBlobs(pub, &pb.SetArtifactVersionBlobsRequest{ArtifactId: "x"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("publisher must not set version blobs: %v", err)
	}
	for _, role := range []string{auth.RoleAdmin, auth.RolePromoterProd} {
		_, err := f.srv.RequestBlobUpload(ctxWithRoles(role), &pb.RequestBlobUploadRequest{Digest: d, Size: 3})
		requireCode(t, err, codes.PermissionDenied, "RequestBlobUpload "+role)
		_, err = f.srv.CommitBlobUpload(ctxWithRoles(role), &pb.CommitBlobUploadRequest{Digest: d, Size: 3})
		requireCode(t, err, codes.PermissionDenied, "CommitBlobUpload "+role)
	}
}
