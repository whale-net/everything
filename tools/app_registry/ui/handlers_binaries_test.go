package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

type fakeBinaryArtifactClient struct {
	pb.ArtifactRegistryClient
	resolveResp *pb.ResolvePromotedBinaryResponse
	resolveErr  error
	resolveReqs []*pb.ResolvePromotedBinaryRequest
	listResp    *pb.ListBinariesResponse
	pinReqs     []*pb.ResolveBinaryRequest
}

func (f *fakeBinaryArtifactClient) ResolveBinary(ctx context.Context, in *pb.ResolveBinaryRequest, opts ...grpc.CallOption) (*pb.ResolveBinaryResponse, error) {
	f.pinReqs = append(f.pinReqs, in)
	return &pb.ResolveBinaryResponse{DownloadUrl: "https://dl/pinned", Sha256: "pin256"}, nil
}

func (f *fakeBinaryArtifactClient) ResolvePromotedBinary(ctx context.Context, in *pb.ResolvePromotedBinaryRequest, opts ...grpc.CallOption) (*pb.ResolvePromotedBinaryResponse, error) {
	f.resolveReqs = append(f.resolveReqs, in)
	return f.resolveResp, f.resolveErr
}

func (f *fakeBinaryArtifactClient) ListBinaries(ctx context.Context, in *pb.ListBinariesRequest, opts ...grpc.CallOption) (*pb.ListBinariesResponse, error) {
	return f.listResp, nil
}

func serveBinaries(fake *fakeBinaryArtifactClient, target string) *httptest.ResponseRecorder {
	app := &App{registry: &RegistryClient{Artifact: fake}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /binaries", app.handleBinaryList)
	mux.HandleFunc("GET /binaries/{domain}/{app}", app.handleBinaryResolve)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestBinaryResolve_Success_DefaultsEnvToProd(t *testing.T) {
	fake := &fakeBinaryArtifactClient{resolveResp: &pb.ResolvePromotedBinaryResponse{
		Version: "v1.2.3", DownloadUrl: "https://dl/x", Sha256: "abc123",
	}}
	rec := serveBinaries(fake, "/binaries/tools/release_helper_go?os=linux&arch=amd64")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body %q", rec.Code, rec.Body.String())
	}
	var got binaryResolution
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := binaryResolution{Binary: "tools/release_helper_go", Version: "v1.2.3", OS: "linux", Arch: "amd64", URL: "https://dl/x", SHA256: "abc123"}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if len(fake.resolveReqs) != 1 || fake.resolveReqs[0].GetEnvironment() != "prod" {
		t.Errorf("env not defaulted to prod: %v", fake.resolveReqs)
	}
}

func TestBinaryResolve_ExplicitEnv(t *testing.T) {
	fake := &fakeBinaryArtifactClient{resolveResp: &pb.ResolvePromotedBinaryResponse{Version: "v1"}}
	serveBinaries(fake, "/binaries/tools/x?os=linux&arch=arm64&env=dev")
	if fake.resolveReqs[0].GetEnvironment() != "dev" {
		t.Errorf("env = %q", fake.resolveReqs[0].GetEnvironment())
	}
}

func TestBinaryResolve_ErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{"unknown binary", status.Error(codes.NotFound, `binary "tools/nope" not found`), 404, "tools/nope"},
		{"unpublished platform", status.Error(codes.NotFound, `platform linux/riscv not published; published: linux/amd64`), 404, "linux/amd64"},
		{"unpromoted env", status.Error(codes.NotFound, `environment "prod" has no promoted version`), 404, "prod"},
		{"invalid argument", status.Error(codes.InvalidArgument, "bad binary name"), 400, "bad binary name"},
		{"internal", status.Error(codes.Internal, "boom"), 502, "boom"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := serveBinaries(&fakeBinaryArtifactClient{resolveErr: c.err}, "/binaries/tools/x?os=linux&arch=amd64")
			if rec.Code != c.code {
				t.Errorf("code = %d, want %d", rec.Code, c.code)
			}
			if !strings.Contains(rec.Body.String(), c.msg) {
				t.Errorf("body %q missing %q", rec.Body.String(), c.msg)
			}
		})
	}
}

func TestBinaryResolve_MissingPlatformParams(t *testing.T) {
	fake := &fakeBinaryArtifactClient{}
	rec := serveBinaries(fake, "/binaries/tools/x?os=linux")
	if rec.Code != http.StatusBadRequest || len(fake.resolveReqs) != 0 {
		t.Errorf("code = %d, calls = %d", rec.Code, len(fake.resolveReqs))
	}
}

func TestBinaryList(t *testing.T) {
	fake := &fakeBinaryArtifactClient{listResp: &pb.ListBinariesResponse{Binaries: []*pb.BinaryInfo{{
		Binary: "tools/x",
		Versions: []*pb.BinaryVersion{{Version: "v1", Platforms: []*pb.BinaryPlatform{
			{Os: "linux", Arch: "amd64", Sha256: "h", ObjectKey: "secret/key"},
		}}},
	}}}}
	rec := serveBinaries(fake, "/binaries")
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, s := range []string{`"binary":"tools/x"`, `"version":"v1"`, `"sha256":"h"`} {
		if !strings.Contains(body, s) {
			t.Errorf("body %q missing %s", body, s)
		}
	}
	if strings.Contains(body, "secret/key") {
		t.Error("object key leaked")
	}
}

func TestBinaryResolve_VersionPin(t *testing.T) {
	fake := &fakeBinaryArtifactClient{}
	rec := serveBinaries(fake, "/binaries/tools/x?os=linux&arch=amd64&version=v9.9.9")
	var got binaryResolution
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != "v9.9.9" || got.URL != "https://dl/pinned" || got.SHA256 != "pin256" {
		t.Errorf("got %+v", got)
	}
	if len(fake.resolveReqs) != 0 || len(fake.pinReqs) != 1 {
		t.Errorf("pin must bypass promotion: promoted=%d pinned=%d", len(fake.resolveReqs), len(fake.pinReqs))
	}
}

// The HTTPS resolver forwards the registry's sha256 verbatim; clients compare
// it against bare hex, so a "sha256:" prefix must never appear.
func TestBinaryResolve_Sha256BareHex(t *testing.T) {
	bare := strings.Repeat("a", 64)
	for _, tc := range []struct{ name, sha string }{{"cas", bare}, {"legacy", "legacyhex"}} {
		fake := &fakeBinaryArtifactClient{resolveResp: &pb.ResolvePromotedBinaryResponse{Version: "v1", DownloadUrl: "https://dl/x", Sha256: tc.sha}}
		rec := serveBinaries(fake, "/binaries/tools/x?os=linux&arch=amd64")
		var got binaryResolution
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.SHA256 != tc.sha || strings.HasPrefix(got.SHA256, "sha256:") {
			t.Errorf("%s: sha256 = %q", tc.name, got.SHA256)
		}
	}
}
