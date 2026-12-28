package server

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

const fwBuildsTestToken = "tok-fwbuilds"

// newFwBuildsTestRegistry seeds one firmware app with n builds (1..n), an
// image app, and a name shared by an app and a chart.
func newFwBuildsTestRegistry(t *testing.T, n int) (*discoveryFakeRegistry, *RegistryClient) {
	t.Helper()
	f, reg := newDiscoveryFakeRegistry(t)
	active := pb.AppStatus_APP_STATUS_ACTIVE
	f.Environments = []*pb.Environment{{EnvironmentId: "e-dev", Key: "dev", Rank: 10}}
	f.Apps = []*pb.App{
		{AppId: "a-fw", Domain: "leaflab", Name: "sensor", FullName: "leaflab-sensor", AppType: "firmware", Status: active},
		{AppId: "a-fw2", Domain: "leaflab", Name: "probe", FullName: "leaflab-probe", AppType: "firmware", Status: active},
		{AppId: "a-api", Domain: "manmanv2", Name: "api", FullName: "manmanv2-api", AppType: "external-api", Status: active},
		{AppId: "a-both", Domain: "manmanv2", Name: "worker", FullName: "manmanv2-worker", AppType: "worker", Status: active},
	}
	f.Charts = []*pb.Chart{{ChartId: "c-both", Domain: "manmanv2", Name: "worker", FullName: "manmanv2-worker", Status: active}}
	for i := 1; i <= n; i++ {
		fwBuildsTestAdd(f, int64(i))
	}
	f.Firmware["leaflab/probe"] = nil
	return f, reg
}

func fwBuildsTestAdd(f *discoveryFakeRegistry, build int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := &pb.Artifact{ArtifactId: fmt.Sprintf("fw-art-%d", build), Kind: pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE,
		AppId: "a-fw", Repository: "leaflab/sensor", Version: fmt.Sprintf("v0.%d.0", build), PublishedAt: 1000 + build,
		State: pb.ArtifactState_ARTIFACT_STATE_PUBLISHED}
	f.Artifacts[a.ArtifactId] = a
	f.Firmware["leaflab/sensor"] = append(f.Firmware["leaflab/sensor"], &pb.FirmwareArtifact{Artifact: a,
		Owner: "leaflab/sensor", BuildNumber: build, GitCommit: fmt.Sprintf("c%d", build), HardwareTarget: "esp32-c6",
		Channel: "prod", ImageSha256: fmt.Sprintf("sha%d", build), ImageSize: 4096})
}

func fwBuildsTestDrain(t *testing.T, reg *RegistryClient, name string, onPage func(page int)) []firmwareBuild {
	t.Helper()
	var all []firmwareBuild
	cursor := ""
	for page := 0; ; page++ {
		out, err := listFirmwareBuilds(discoveryCallerCtx(fwBuildsTestToken), reg, listFirmwareBuildsIn{Name: name, Cursor: cursor})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		all = append(all, out.Builds...)
		if out.More != (out.NextCursor != "") {
			t.Fatalf("page %d: more=%v next_cursor=%q", page, out.More, out.NextCursor)
		}
		if !out.More {
			return all
		}
		if onPage != nil {
			onPage(page)
		}
		cursor = out.NextCursor
		if page > 100 {
			t.Fatal("cursor never ended")
		}
	}
}

func TestListFirmwareBuildsNewestFirstWithProvenance(t *testing.T) {
	f, reg := newFwBuildsTestRegistry(t, 3)
	out, err := listFirmwareBuilds(discoveryCallerCtx(fwBuildsTestToken), reg, listFirmwareBuildsIn{Name: "leaflab-sensor"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Owner != "leaflab/sensor" || out.Name != "leaflab-sensor" || out.More {
		t.Fatalf("got %+v", out)
	}
	var got []int64
	for _, b := range out.Builds {
		got = append(got, b.BuildNumber)
	}
	if fmt.Sprint(got) != "[3 2 1]" {
		t.Fatalf("build order %v, want [3 2 1]", got)
	}
	b := out.Builds[0]
	want := firmwareBuild{ArtifactID: "fw-art-3", Version: "v0.3.0", BuildNumber: 3, PublishedAt: 1003, GitCommit: "c3",
		HardwareTarget: "esp32-c6", Channel: "prod", ImageSHA256: "sha3", ImageSize: 4096, State: "published"}
	if b != want {
		t.Fatalf("entry %+v, want %+v", b, want)
	}
	for _, c := range f.Calls() {
		if c.Auth != "Bearer "+fwBuildsTestToken {
			t.Fatalf("%s carried %q, want the caller's token", c.Method, c.Auth)
		}
		if !strings.HasPrefix(c.Method, "List") && !strings.HasPrefix(c.Method, "Get") {
			t.Fatalf("made non-read call %s", c.Method)
		}
	}
}

func TestListFirmwareBuildsEmpty(t *testing.T) {
	_, reg := newFwBuildsTestRegistry(t, 0)
	out, err := listFirmwareBuilds(discoveryCallerCtx(fwBuildsTestToken), reg, listFirmwareBuildsIn{Name: "leaflab-probe"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Builds == nil || len(out.Builds) != 0 || out.More {
		t.Fatalf("got %+v, want empty non-nil builds", out)
	}
}

func TestListFirmwareBuildsPaginationExactlyOnce(t *testing.T) {
	total := 2*MCPPageSize + 7
	f, reg := newFwBuildsTestRegistry(t, total)
	f.PageCap = 13 // registry pages smaller than MCP pages
	got := fwBuildsTestDrain(t, reg, "leaflab-sensor", nil)
	if len(got) != total {
		t.Fatalf("got %d builds, want %d", len(got), total)
	}
	for i, b := range got {
		if want := int64(total - i); b.BuildNumber != want {
			t.Fatalf("position %d: build %d, want %d", i, b.BuildNumber, want)
		}
	}
}

func TestListFirmwareBuildsNewBuildsDoNotShiftWalk(t *testing.T) {
	total := MCPPageSize + 5
	f, reg := newFwBuildsTestRegistry(t, total)
	next := int64(total)
	got := fwBuildsTestDrain(t, reg, "leaflab-sensor", func(int) {
		next++
		fwBuildsTestAdd(f, next)
	})
	if len(got) != total {
		t.Fatalf("got %d builds, want the %d present at the first page", len(got), total)
	}
	seen := map[int64]bool{}
	for _, b := range got {
		if seen[b.BuildNumber] || b.BuildNumber > int64(total) {
			t.Fatalf("build %d duplicated or newer than the walk", b.BuildNumber)
		}
		seen[b.BuildNumber] = true
	}
}

func TestListFirmwareBuildsUnknownNameListsFirmwareNames(t *testing.T) {
	_, reg := newFwBuildsTestRegistry(t, 1)
	_, err := listFirmwareBuilds(discoveryCallerCtx(fwBuildsTestToken), reg, listFirmwareBuildsIn{Name: "leaflab-nope"})
	var u *UnknownValueError
	if !errors.As(err, &u) {
		t.Fatalf("got %v, want UnknownValueError", err)
	}
	if u.Kind != "firmware name" || fmt.Sprint(u.Valid) != "[leaflab-probe leaflab-sensor]" {
		t.Fatalf("got %+v", u)
	}
}

func TestListFirmwareBuildsNonFirmwareNameRejected(t *testing.T) {
	f, reg := newFwBuildsTestRegistry(t, 1)
	for name, kind := range map[string]string{"manmanv2-api": "image", "manmanv2-worker": "chart and image"} {
		_, err := listFirmwareBuilds(discoveryCallerCtx(fwBuildsTestToken), reg, listFirmwareBuildsIn{Name: name})
		if err == nil {
			t.Fatalf("%s: accepted as firmware", name)
		}
		msg := err.Error()
		for _, want := range []string{name, kind, "not firmware", "leaflab-sensor"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: error %q should mention %q", name, msg, want)
			}
		}
	}
	if n := f.CallCount("ListFirmwareArtifacts"); n != 0 {
		t.Fatalf("ListFirmwareArtifacts called %d times for non-firmware names", n)
	}
}

func TestListFirmwareBuildsForeignCursorRejected(t *testing.T) {
	_, reg := newFwBuildsTestRegistry(t, MCPPageSize+1)
	ctx := discoveryCallerCtx(fwBuildsTestToken)
	first, err := listFirmwareBuilds(ctx, reg, listFirmwareBuildsIn{Name: "leaflab-sensor"})
	if err != nil || !first.More {
		t.Fatalf("first page: more=%v err=%v", first.More, err)
	}
	for name, cursor := range map[string]string{
		"other name": first.NextCursor,
		"other tool": EncodeCursor("list_apps", firmwareBuildsFilters{Name: "leaflab-sensor"}, CursorState{Offset: 1}),
		"garbage":    "not-a-cursor",
	} {
		in := listFirmwareBuildsIn{Name: "leaflab-sensor", Cursor: cursor}
		if name == "other name" {
			in.Name = "leaflab-probe"
		}
		if _, err := listFirmwareBuilds(ctx, reg, in); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("%s: got %v, want ErrInvalidCursor", name, err)
		}
	}
}

func TestListFirmwareBuildsDeniedCallerGetsRegistryDenial(t *testing.T) {
	f, reg := newFwBuildsTestRegistry(t, 1)
	f.Denied[fwBuildsTestToken] = true
	_, err := listFirmwareBuilds(discoveryCallerCtx(fwBuildsTestToken), reg, listFirmwareBuildsIn{Name: "leaflab-sensor"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("got %v, want the registry's PermissionDenied", err)
	}
}

// An entry's artifact_id is accepted by promote's preview and previews
// that firmware version.
func TestListFirmwareBuildsArtifactIDRoundTripsToPromotePreview(t *testing.T) {
	_, reg := newFwBuildsTestRegistry(t, 2)
	ctx := discoveryCallerCtx(fwBuildsTestToken)
	out, err := listFirmwareBuilds(ctx, reg, listFirmwareBuildsIn{Name: "leaflab-sensor"})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range out.Builds {
		p, err := previewPromote(ctx, reg, promoteIn{ArtifactID: b.ArtifactID, Environment: "dev", IdempotencyKey: "k"})
		if err != nil {
			t.Fatalf("preview %s: %v", b.ArtifactID, err)
		}
		if p.To.ArtifactID != b.ArtifactID || p.To.Version != b.Version || p.Kind != "firmware" {
			t.Fatalf("preview %+v, want artifact %s version %s kind firmware", p, b.ArtifactID, b.Version)
		}
	}
}
