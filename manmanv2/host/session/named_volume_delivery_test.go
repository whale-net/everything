package session

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/whale-net/everything/libs/go/docker"
	"github.com/whale-net/everything/manmanv2/host/config"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
)

type copyCall struct {
	containerID string
	dst         string
	archive     []byte
}

// fakeDocker records the order of container lifecycle calls and the archives
// copied into containers.
type fakeDocker struct {
	mu      sync.Mutex
	calls   []string
	copies  []copyCall
	created docker.ContainerConfig
	copyErr error
}

func (f *fakeDocker) record(c string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

func (f *fakeDocker) CreateContainer(_ context.Context, cfg docker.ContainerConfig) (string, error) {
	f.record("create")
	f.created = cfg
	return "ctr-1", nil
}

func (f *fakeDocker) StartContainer(context.Context, string) error {
	f.record("start")
	return nil
}

func (f *fakeDocker) StopContainer(context.Context, string, *time.Duration) error {
	f.record("stop")
	return nil
}

func (f *fakeDocker) RemoveContainer(context.Context, string, bool) error {
	f.record("remove")
	return nil
}

func (f *fakeDocker) PullImage(context.Context, string) error {
	f.record("pull")
	return nil
}

// Reports running so the log reader's immediate EOF is not treated as a crash.
func (f *fakeDocker) GetContainerStatus(context.Context, string) (*docker.ContainerStatus, error) {
	return &docker.ContainerStatus{Running: true}, nil
}

func (f *fakeDocker) ListContainers(context.Context, map[string]string) ([]docker.ContainerStatus, error) {
	return nil, nil
}

func (f *fakeDocker) GetContainerLogs(context.Context, string, bool, string, string, bool) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (f *fakeDocker) AttachToContainer(context.Context, string) (types.HijackedResponse, error) {
	return types.HijackedResponse{}, errors.New("not supported")
}

func (f *fakeDocker) RemoveNetwork(context.Context, string) error { return nil }

func (f *fakeDocker) CopyToContainer(_ context.Context, containerID, dst string, content io.Reader) error {
	data, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	f.record("copy")
	f.mu.Lock()
	f.copies = append(f.copies, copyCall{containerID: containerID, dst: dst, archive: data})
	f.mu.Unlock()
	return f.copyErr
}

func (f *fakeDocker) callOrder() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// fakeAPI serves only GetSessionConfiguration; other methods panic via the nil embed.
type fakeAPI struct {
	pb.ManManAPIClient
	configs []*pb.RenderedConfiguration
}

func (f *fakeAPI) GetSessionConfiguration(context.Context, *pb.GetSessionConfigurationRequest, ...grpc.CallOption) (*pb.GetSessionConfigurationResponse, error) {
	return &pb.GetSessionConfigurationResponse{Configurations: f.configs}, nil
}

func useTempDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	prev := InternalDataDir
	InternalDataDir = dir
	t.Cleanup(func() { InternalDataDir = prev })
	return dir
}

func namedVolumeConfig() *pb.RenderedConfiguration {
	return &pb.RenderedConfiguration{
		StrategyName:   "server-settings",
		StrategyType:   "file_json",
		TargetPath:     "/game/savegame/settings.json",
		OrderedPatches: true,
		Patches:        []*pb.PatchLayer{{Level: "server_game_config", PatchContent: `{"name":"named"}`, VolumeId: 9}},
		Target: &pb.PatchTarget{
			VolumeId:            9,
			VolumeName:          "savegame",
			VolumeType:          "named",
			VolumeContainerPath: "/game/savegame",
			RelativePath:        "cfg/settings.json",
			ContainerPath:       "/game/savegame/cfg/settings.json",
		},
	}
}

func bindVolumeConfig() *pb.RenderedConfiguration {
	return &pb.RenderedConfiguration{
		StrategyName:   "bind-settings",
		StrategyType:   "file_json",
		TargetPath:     "/data/bind.json",
		OrderedPatches: true,
		Patches:        []*pb.PatchLayer{{Level: "server_game_config", PatchContent: `{"name":"bind"}`, VolumeId: 3}},
		Target: &pb.PatchTarget{
			VolumeId:            3,
			VolumeName:          "data",
			VolumeType:          "bind",
			VolumeContainerPath: "/data",
			VolumeHostSubpath:   "data",
			RelativePath:        "bind.json",
			ContainerPath:       "/data/bind.json",
		},
	}
}

func readTar(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("read tar: %v", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read tar entry: %v", err)
		}
		out[hdr.Name] = string(data)
	}
}

func indexOf(calls []string, c string) int {
	for i, v := range calls {
		if v == c {
			return i
		}
	}
	return -1
}

func TestStartSessionDeliversNamedVolumeFilesAfterCreateBeforeStart(t *testing.T) {
	dataDir := useTempDataDir(t)
	fd := &fakeDocker{}
	sm := NewSessionManager(fd, "test", "/host/data", &fakeAPI{
		configs: []*pb.RenderedConfiguration{namedVolumeConfig(), bindVolumeConfig()},
	}, nil, nil)

	err := sm.StartSession(context.Background(), &StartSessionCommand{
		SessionID: 1,
		SGCID:     5,
		ServerID:  2,
		Image:     "game:latest",
		Volumes: []VolumeMount{
			{Name: "savegame", ContainerPath: "/game/savegame", VolumeType: "named"},
			{Name: "data", ContainerPath: "/data", HostSubpath: "data", VolumeType: "bind"},
		},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	// Docker initialises an empty named volume from the image at create, so the
	// copy must come after create and before start.
	calls := fd.callOrder()
	create, cp, start := indexOf(calls, "create"), indexOf(calls, "copy"), indexOf(calls, "start")
	if create < 0 || cp < 0 || start < 0 || !(create < cp && cp < start) {
		t.Fatalf("want create < copy < start, got %v", calls)
	}

	if !strings.Contains(strings.Join(fd.created.Volumes, ","), "manman-sgc-test-5-savegame:/game/savegame") {
		t.Errorf("named volume not mounted: %v", fd.created.Volumes)
	}

	if len(fd.copies) != 1 {
		t.Fatalf("want exactly the named-volume file copied, got %d copies", len(fd.copies))
	}
	c := fd.copies[0]
	if c.containerID != "ctr-1" {
		t.Errorf("copied into %q, want ctr-1", c.containerID)
	}
	if c.dst != "/game/savegame" {
		t.Errorf("copy destination = %q, want the volume mount /game/savegame", c.dst)
	}
	entries := readTar(t, c.archive)
	if len(entries) != 1 || !strings.Contains(entries["cfg/settings.json"], `"named"`) {
		t.Errorf("tar entries = %v, want cfg/settings.json with rendered content", entries)
	}

	sgcDir := filepath.Join(dataDir, "sgc-test-5")
	bindData, err := os.ReadFile(filepath.Join(sgcDir, "data", "bind.json"))
	if err != nil || !strings.Contains(string(bindData), `"bind"`) {
		t.Errorf("bind-volume file not written to host path: %q (%v)", bindData, err)
	}
	if _, err := os.Stat(filepath.Join(sgcDir, "cfg", "settings.json")); !os.IsNotExist(err) {
		t.Errorf("named-volume file must not be written as a host file, stat err = %v", err)
	}

	_ = sm.StopSession(context.Background(), 1, true)
}

func TestStartSessionNamedVolumeCopyFailureDoesNotStart(t *testing.T) {
	useTempDataDir(t)
	fd := &fakeDocker{copyErr: errors.New("boom")}
	sm := NewSessionManager(fd, "test", "/host/data", &fakeAPI{
		configs: []*pb.RenderedConfiguration{namedVolumeConfig()},
	}, nil, nil)

	err := sm.StartSession(context.Background(), &StartSessionCommand{
		SessionID: 2, SGCID: 6, ServerID: 2, Image: "game:latest",
		Volumes: []VolumeMount{{Name: "savegame", ContainerPath: "/game/savegame", VolumeType: "named"}},
	})
	if err == nil {
		t.Fatal("expected error when copy into named volume fails")
	}
	if indexOf(fd.callOrder(), "start") >= 0 {
		t.Errorf("container started despite failed delivery: %v", fd.callOrder())
	}
	if _, ok := sm.stateManager.GetSession(2); ok {
		t.Error("failed session left in state manager")
	}
}

func TestNamedVolumeArchiveRejectsEscape(t *testing.T) {
	f := &config.RenderedFile{NamedVolume: "v", VolumeContainerPath: "/v", VolumeRelativePath: "../etc/passwd", Content: "x"}
	if _, _, err := namedVolumeArchive(f); err == nil {
		t.Fatal("expected error for path escaping the volume")
	}
}
