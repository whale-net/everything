package cmd

import (
	"context"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc"
)

type fakeBroker struct {
	exists            bool
	requests, commits int
}

func (f *fakeBroker) RequestBlobUpload(context.Context, *pb.RequestBlobUploadRequest, ...grpc.CallOption) (*pb.RequestBlobUploadResponse, error) {
	f.requests++
	if f.exists {
		return &pb.RequestBlobUploadResponse{Exists: true}, nil
	}
	return &pb.RequestBlobUploadResponse{UploadUrl: "https://store/put"}, nil
}

func (f *fakeBroker) CommitBlobUpload(context.Context, *pb.CommitBlobUploadRequest, ...grpc.CallOption) (*pb.CommitBlobUploadResponse, error) {
	f.commits++
	f.exists = true
	return &pb.CommitBlobUploadResponse{}, nil
}

// A re-run after upload succeeded (record failed) must do no PUT/commit and
// yield the same digest/key, so the record step reuses the signed image.
func TestUploadBlob_RerunIsRecordOnly(t *testing.T) {
	b := &fakeBroker{}
	puts := 0
	put := func(string, []byte) error { puts++; return nil }
	data := []byte("signed-image")

	first, err := uploadBlob(context.Background(), b, put, data, "firmware")
	if err != nil || first.AlreadyStored || puts != 1 || b.commits != 1 {
		t.Fatalf("first run: %+v err=%v puts=%d commits=%d", first, err, puts, b.commits)
	}
	second, err := uploadBlob(context.Background(), b, put, data, "firmware")
	if err != nil {
		t.Fatal(err)
	}
	if !second.AlreadyStored || puts != 1 || b.commits != 1 {
		t.Fatalf("re-run uploaded again: %+v puts=%d commits=%d", second, puts, b.commits)
	}
	if second.SHA256 != first.SHA256 || second.StorageKey != first.StorageKey || second.Size != first.Size {
		t.Fatalf("re-run result differs: %+v vs %+v", first, second)
	}
	if second.StorageKey != "blobs/sha256/"+second.SHA256 {
		t.Fatalf("storage key = %q", second.StorageKey)
	}
}
