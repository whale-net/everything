package handlers

import (
	"net/url"
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// assertPresignedURL checks the exact scheme, host, and path of a presigned
// URL and that it is signed, without pinning the non-deterministic query.
func assertPresignedURL(t *testing.T, field, got, wantHost, wantPath string) {
	t.Helper()
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("%s = %q is not a valid URL: %v", field, got, err)
	}
	if u.Scheme != "https" {
		t.Errorf("%s scheme = %q, want https", field, u.Scheme)
	}
	if u.Host != wantHost {
		t.Errorf("%s host = %q, want %q", field, u.Host, wantHost)
	}
	if u.Path != wantPath {
		t.Errorf("%s path = %q, want %q", field, u.Path, wantPath)
	}
	if u.Query().Get("X-Amz-Signature") == "" {
		t.Errorf("%s = %q is not signed", field, got)
	}
}

func TestResolveBinaryURL_DomainAppResolvesFromPlatformRow(t *testing.T) {
	f := seedBinaries(t)
	ctx := authedCtx()

	resp, err := f.srv.ResolveBinaryURL(ctx, &pb.ResolveBinaryURLRequest{
		Binary: "beta/tool", Version: "v2.0.0", Os: "darwin", Arch: "arm64",
	})
	if err != nil {
		t.Fatalf("ResolveBinaryURL: %v", err)
	}
	host := "bkt.s3.example.com"
	assertPresignedURL(t, "download_url", resp.DownloadUrl, host, "/beta/tool/v2.0.0/darwin_arm64")
	assertPresignedURL(t, "checksum_manifest_url", resp.ChecksumManifestUrl, host, "/beta/tool/v2.0.0/checksums.txt")
}

func TestResolveBinaryURL_BareNameRejected(t *testing.T) {
	f := seedBinaries(t)
	_, err := f.srv.ResolveBinaryURL(authedCtx(), &pb.ResolveBinaryURLRequest{
		Binary: "tool", Version: "v1.0.0", Os: "linux", Arch: "amd64",
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v (%v)", status.Code(err), err)
	}
}

func TestResolveBinaryURL_UnknownBinaryIsNotFound(t *testing.T) {
	f := seedBinaries(t)
	_, err := f.srv.ResolveBinaryURL(authedCtx(), &pb.ResolveBinaryURLRequest{
		Binary: "beta/missing", Version: "v1.0.0", Os: "linux", Arch: "amd64",
	})
	if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "beta/missing") {
		t.Fatalf("expected NotFound naming the binary, got %v (%v)", status.Code(err), err)
	}
}

func TestResolveBinaryURL_UnknownVersionIsNotFound(t *testing.T) {
	f := seedBinaries(t)
	_, err := f.srv.ResolveBinaryURL(authedCtx(), &pb.ResolveBinaryURLRequest{
		Binary: "beta/tool", Version: "v9.9.9", Os: "linux", Arch: "amd64",
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound, got %v (%v)", status.Code(err), err)
	}
}

func TestResolveBinaryURL_UnpublishedPlatformNamesRequestedAndPublished(t *testing.T) {
	f := seedBinaries(t)
	_, err := f.srv.ResolveBinaryURL(authedCtx(), &pb.ResolveBinaryURLRequest{
		Binary: "beta/tool", Version: "v2.0.0", Os: "windows", Arch: "amd64",
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound, got %v (%v)", status.Code(err), err)
	}
	for _, want := range []string{"windows/amd64", "linux/amd64", "darwin/arm64"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestResolveBinaryURL_MissingFieldsAreRejected(t *testing.T) {
	f := seedBinaries(t)
	cases := map[string]*pb.ResolveBinaryURLRequest{
		"missing os":      {Binary: "beta/tool", Version: "v2.0.0", Arch: "amd64"},
		"missing arch":    {Binary: "beta/tool", Version: "v2.0.0", Os: "linux"},
		"missing version": {Binary: "beta/tool", Os: "linux", Arch: "amd64"},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.srv.ResolveBinaryURL(authedCtx(), req)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("expected InvalidArgument, got %v (%v)", status.Code(err), err)
			}
		})
	}
}
