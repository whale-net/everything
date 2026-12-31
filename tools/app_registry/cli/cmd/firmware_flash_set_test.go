package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc"
)

func flashSetManifestFixture() (flashSetManifest, map[string][]byte) {
	data := map[string][]byte{
		"bootloader": []byte("bootloader-bytes"),
		"partitions": []byte("partition-table-bytes"),
		"otadata":    []byte("otadata-bytes"),
		"app":        []byte("unsigned-app-image"),
	}
	offset := map[string]int64{
		"bootloader": 0x1000,
		"partitions": 0x8000,
		"otadata":    0xe000,
		"app":        0x10000,
	}
	m := flashSetManifest{Chip: "esp32", FlashSize: "4MB"}
	for _, name := range []string{"bootloader", "partitions", "otadata", "app"} {
		sum := sha256.Sum256(data[name])
		m.Parts = append(m.Parts, flashSetPart{
			Name: name, Offset: offset[name], Size: int64(len(data[name])), SHA256: hex.EncodeToString(sum[:]),
		})
	}
	return m, data
}

func writeFlashSetDirAt(t *testing.T, dir string, m flashSetManifest, data map[string][]byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, b := range data {
		if err := os.WriteFile(filepath.Join(dir, name+".bin"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "flash_set.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFlashSetDir(t *testing.T, m flashSetManifest, data map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	writeFlashSetDirAt(t, dir, m, data)
	return dir
}

func TestLoadFlashSet_Valid(t *testing.T) {
	m, data := flashSetManifestFixture()
	dir := writeFlashSetDir(t, m, data)
	got, gotData, err := loadFlashSet(dir)
	if err != nil {
		t.Fatalf("load flash set: %v", err)
	}
	if got.Chip != "esp32" || got.FlashSize != "4MB" {
		t.Fatalf("chip/flash_size = %q/%q, want esp32/4MB", got.Chip, got.FlashSize)
	}
	if len(got.Parts) != 4 {
		t.Fatalf("got %d parts, want 4", len(got.Parts))
	}
	for _, want := range m.Parts {
		var found *flashSetPart
		for i := range got.Parts {
			if got.Parts[i].Name == want.Name {
				found = &got.Parts[i]
			}
		}
		if found == nil || found.Offset != want.Offset || found.Size != want.Size || found.SHA256 != want.SHA256 {
			t.Fatalf("part %s = %+v, want %+v", want.Name, found, want)
		}
		if string(gotData[want.Name]) != string(data[want.Name]) {
			t.Fatalf("part %s bytes = %q, want %q", want.Name, gotData[want.Name], data[want.Name])
		}
	}
}

func TestLoadFlashSet_NormalizesUppercaseSHA(t *testing.T) {
	m, data := flashSetManifestFixture()
	m.Parts[0].SHA256 = strings.ToUpper(m.Parts[0].SHA256)
	dir := writeFlashSetDir(t, m, data)
	got, _, err := loadFlashSet(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Parts[0].SHA256 != m.Parts[0].SHA256 && got.Parts[0].SHA256 != strings.ToLower(m.Parts[0].SHA256) {
		t.Fatalf("sha = %q", got.Parts[0].SHA256)
	}
	if got.Parts[0].SHA256 != strings.ToLower(m.Parts[0].SHA256) {
		t.Fatalf("sha not normalized to lowercase: %q", got.Parts[0].SHA256)
	}
}

func TestLoadFlashSet_RejectsIncompleteOrCorruptSet(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(t *testing.T) string
		wantSubstr string
	}{
		{
			name: "missing manifest",
			setup: func(t *testing.T) string {
				return t.TempDir()
			},
			wantSubstr: "flash_set.json",
		},
		{
			name: "invalid manifest json",
			setup: func(t *testing.T) string {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "flash_set.json"), []byte("{"), 0o644); err != nil {
					t.Fatal(err)
				}
				return dir
			},
			wantSubstr: "parse flash_set.json",
		},
		{
			name: "missing chip",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Chip = ""
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: "chip",
		},
		{
			name: "missing flash_size",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.FlashSize = ""
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: "flash_size",
		},
		{
			name: "unknown part",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Parts = append(m.Parts, flashSetPart{Name: "identity", Offset: 0x3d0000, Size: 0x20000, SHA256: strings.Repeat("a", 64)})
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: `"identity"`,
		},
		{
			name: "duplicate part",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Parts = append(m.Parts, m.Parts[0])
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: `duplicate part "bootloader"`,
		},
		{
			name: "negative offset",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Parts[0].Offset = -1
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: "offset",
		},
		{
			name: "non-positive size",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Parts[0].Size = 0
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: "size",
		},
		{
			name: "missing sha256",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Parts[0].SHA256 = ""
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: "sha256",
		},
		{
			name: "missing required part",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Parts = m.Parts[:3]
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: `missing part "app"`,
		},
		{
			name: "missing part file",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				dir := writeFlashSetDir(t, m, data)
				if err := os.Remove(filepath.Join(dir, "bootloader.bin")); err != nil {
					t.Fatal(err)
				}
				return dir
			},
			wantSubstr: `flash set part "bootloader"`,
		},
		{
			name: "size mismatch",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				data["app"] = append(data["app"], 'x')
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: "size",
		},
		{
			name: "sha256 mismatch",
			setup: func(t *testing.T) string {
				m, data := flashSetManifestFixture()
				m.Parts[3].SHA256 = strings.Repeat("0", 64)
				return writeFlashSetDir(t, m, data)
			},
			wantSubstr: "sha256",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.setup(t)
			_, _, err := loadFlashSet(dir)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error %q should contain %q", err.Error(), tc.wantSubstr)
			}
		})
	}
}

func TestLoadFlashSet_AppFallsBackToImageBin(t *testing.T) {
	t.Run("image.bin in flash set directory", func(t *testing.T) {
		m, data := flashSetManifestFixture()
		dir := writeFlashSetDir(t, m, data)
		if err := os.Remove(filepath.Join(dir, "app.bin")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "image.bin"), data["app"], 0o644); err != nil {
			t.Fatal(err)
		}
		got, gotData, err := loadFlashSet(dir)
		if err != nil {
			t.Fatalf("load with image.bin: %v", err)
		}
		if len(got.Parts) != 4 || string(gotData["app"]) != string(data["app"]) {
			t.Fatalf("parts = %d, app = %q", len(got.Parts), gotData["app"])
		}
	})

	t.Run("sibling build output image.bin", func(t *testing.T) {
		m, data := flashSetManifestFixture()
		root := t.TempDir()
		dir := filepath.Join(root, "flash_set")
		withoutApp := map[string][]byte{}
		for name, b := range data {
			if name != "app" {
				withoutApp[name] = b
			}
		}
		writeFlashSetDirAt(t, dir, m, withoutApp)
		if err := os.WriteFile(filepath.Join(root, "image.bin"), data["app"], 0o644); err != nil {
			t.Fatal(err)
		}
		got, gotData, err := loadFlashSet(dir)
		if err != nil {
			t.Fatalf("load with sibling image.bin: %v", err)
		}
		if len(got.Parts) != 4 || string(gotData["app"]) != string(data["app"]) {
			t.Fatalf("parts = %d, app = %q", len(got.Parts), gotData["app"])
		}
	})
}

type flashSetFakeArtifactClient struct {
	pb.ArtifactRegistryClient
	putBase      string
	exists       map[string]bool
	blobRequests []*pb.RequestBlobUploadRequest
	commits      []*pb.CommitBlobUploadRequest
	recorded     *pb.RecordFirmwareArtifactRequest
	recordResp   *pb.RecordFirmwareArtifactResponse
	recordErr    error
}

func (f *flashSetFakeArtifactClient) RequestBlobUpload(_ context.Context, in *pb.RequestBlobUploadRequest, _ ...grpc.CallOption) (*pb.RequestBlobUploadResponse, error) {
	f.blobRequests = append(f.blobRequests, in)
	if f.exists[in.GetDigest()] {
		return &pb.RequestBlobUploadResponse{Exists: true}, nil
	}
	return &pb.RequestBlobUploadResponse{UploadUrl: f.putBase + "/put/" + strings.TrimPrefix(in.GetDigest(), "sha256:")}, nil
}

func (f *flashSetFakeArtifactClient) CommitBlobUpload(_ context.Context, in *pb.CommitBlobUploadRequest, _ ...grpc.CallOption) (*pb.CommitBlobUploadResponse, error) {
	f.commits = append(f.commits, in)
	if f.exists == nil {
		f.exists = map[string]bool{}
	}
	f.exists[in.GetDigest()] = true
	return &pb.CommitBlobUploadResponse{}, nil
}

func (f *flashSetFakeArtifactClient) RecordFirmwareArtifact(_ context.Context, in *pb.RecordFirmwareArtifactRequest, _ ...grpc.CallOption) (*pb.RecordFirmwareArtifactResponse, error) {
	f.recorded = in
	if f.recordErr != nil {
		return nil, f.recordErr
	}
	if f.recordResp != nil {
		return f.recordResp, nil
	}
	return &pb.RecordFirmwareArtifactResponse{BuildNumber: in.GetBuildNumber()}, nil
}

func newFlashSetUploadRecorder(t *testing.T) (*httptest.Server, func() map[string][]byte) {
	t.Helper()
	var mu sync.Mutex
	uploads := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		uploads[r.URL.Path] = body
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, func() map[string][]byte {
		mu.Lock()
		defer mu.Unlock()
		out := make(map[string][]byte, len(uploads))
		for k, v := range uploads {
			out[k] = v
		}
		return out
	}
}

func flashSetCLIReq(data map[string][]byte) *pb.RecordFirmwareArtifactRequest {
	app := data["app"]
	sum := sha256.Sum256(app)
	appSHA := hex.EncodeToString(sum[:])
	return &pb.RecordFirmwareArtifactRequest{
		Owner: "leaflab/fw", BuildNumber: 7, GitCommit: "abc", SignatureDigest: "sig",
		KeySlotId: "slot0", Channel: "prod", HardwareTarget: "esp32",
		ImageSize: int64(len(app)), ImageSha256: appSHA,
		StorageBucket: "blobs", StorageKey: "blobs/sha256/" + appSHA,
	}
}

func TestRecordFirmwareFlashSet_UploadsEveryPartAndRecords(t *testing.T) {
	m, data := flashSetManifestFixture()
	dir := writeFlashSetDir(t, m, data)
	uploadSrv, uploads := newFlashSetUploadRecorder(t)
	fake := &flashSetFakeArtifactClient{putBase: uploadSrv.URL}
	rc := &registryClient{Artifact: fake}
	req := flashSetCLIReq(data)

	cmd := newFirmwareRecordCmd()
	cmd.SetContext(context.Background())
	if err := recordFirmwareFlashSet(cmd, rc, req, dir); err != nil {
		t.Fatalf("recordFirmwareFlashSet: %v", err)
	}

	if len(fake.blobRequests) != 4 || len(fake.commits) != 4 {
		t.Fatalf("blob requests/commits = %d/%d, want 4/4", len(fake.blobRequests), len(fake.commits))
	}
	for _, r := range fake.blobRequests {
		if r.GetMediaKind() != firmwareFlashPartMediaKind {
			t.Errorf("media kind = %q, want %q", r.GetMediaKind(), firmwareFlashPartMediaKind)
		}
	}
	gotUploads := uploads()
	if len(gotUploads) != 4 {
		t.Fatalf("presigned PUTs = %d, want 4", len(gotUploads))
	}
	for _, want := range m.Parts {
		body, ok := gotUploads["/put/"+want.SHA256]
		if !ok {
			t.Fatalf("no PUT for part %s digest %s", want.Name, want.SHA256)
		}
		if string(body) != string(data[want.Name]) {
			t.Fatalf("PUT body for %s = %q, want %q", want.Name, body, data[want.Name])
		}
	}

	if fake.recorded == nil {
		t.Fatal("RecordFirmwareArtifact was not called")
	}
	if fake.recorded != req {
		t.Fatal("record request was not the caller's request")
	}
	if req.GetChip() != "esp32" || req.GetFlashSize() != "4MB" {
		t.Fatalf("chip/flash_size = %q/%q, want esp32/4MB", req.GetChip(), req.GetFlashSize())
	}
	if len(req.GetFlashParts()) != 4 {
		t.Fatalf("recorded %d flash parts, want 4", len(req.GetFlashParts()))
	}
	for _, want := range m.Parts {
		var found *pb.FirmwareFlashPart
		for _, p := range req.GetFlashParts() {
			if p.GetName() == want.Name {
				found = p
			}
		}
		if found == nil {
			t.Fatalf("record request is missing part %q", want.Name)
		}
		if found.GetOffset() != want.Offset || found.GetSize() != want.Size || found.GetSha256() != want.SHA256 {
			t.Errorf("part %s = %+v, want offset=%d size=%d sha=%s", want.Name, found, want.Offset, want.Size, want.SHA256)
		}
		if found.GetStorageKey() != "blobs/sha256/"+want.SHA256 {
			t.Errorf("part %s storage key = %q", want.Name, found.GetStorageKey())
		}
	}
}

func TestRecordFirmwareFlashSet_RejectsBadSetBeforeAnyUpload(t *testing.T) {
	t.Run("incomplete manifest", func(t *testing.T) {
		m, data := flashSetManifestFixture()
		m.Parts = flashSetPartsWithoutManifestPart(m.Parts, "app")
		dir := writeFlashSetDir(t, m, data)
		fake := &flashSetFakeArtifactClient{}
		cmd := newFirmwareRecordCmd()
		cmd.SetContext(context.Background())
		err := recordFirmwareFlashSet(cmd, &registryClient{Artifact: fake}, &pb.RecordFirmwareArtifactRequest{}, dir)
		if err == nil || !strings.Contains(err.Error(), `"app"`) {
			t.Fatalf("error = %v, want missing app", err)
		}
		if len(fake.blobRequests) != 0 || len(fake.commits) != 0 || fake.recorded != nil {
			t.Fatalf("bad set reached registry: requests=%d commits=%d recorded=%v",
				len(fake.blobRequests), len(fake.commits), fake.recorded != nil)
		}
	})

	t.Run("digest mismatch", func(t *testing.T) {
		m, data := flashSetManifestFixture()
		m.Parts[3].SHA256 = strings.Repeat("0", 64)
		dir := writeFlashSetDir(t, m, data)
		fake := &flashSetFakeArtifactClient{}
		cmd := newFirmwareRecordCmd()
		cmd.SetContext(context.Background())
		err := recordFirmwareFlashSet(cmd, &registryClient{Artifact: fake}, &pb.RecordFirmwareArtifactRequest{}, dir)
		if err == nil || !strings.Contains(err.Error(), "sha256") {
			t.Fatalf("error = %v, want sha256 mismatch", err)
		}
		if len(fake.blobRequests) != 0 || len(fake.commits) != 0 || fake.recorded != nil {
			t.Fatalf("corrupt set reached registry: requests=%d commits=%d recorded=%v",
				len(fake.blobRequests), len(fake.commits), fake.recorded != nil)
		}
	})
}

func flashSetPartsWithoutManifestPart(parts []flashSetPart, name string) []flashSetPart {
	out := make([]flashSetPart, 0, len(parts))
	for _, p := range parts {
		if p.Name != name {
			out = append(out, p)
		}
	}
	return out
}

func TestNewFirmwareRecordCmd_HasFlashSetFlag(t *testing.T) {
	c := newFirmwareRecordCmd()
	if c.Flags().Lookup("flash-set") == nil {
		t.Fatal("firmware record does not expose --flash-set")
	}
}
