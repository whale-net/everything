package handlers

import (
	"context"
	"fmt"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
)

// fakeVolumeGetRepo serves GameConfigVolumeRepository.Get from a fixed map.
type fakeVolumeGetRepo struct {
	repository.GameConfigVolumeRepository
	vols map[int64]*manman.GameConfigVolume
}

func (f *fakeVolumeGetRepo) Get(_ context.Context, id int64) (*manman.GameConfigVolume, error) {
	v, ok := f.vols[id]
	if !ok {
		return nil, fmt.Errorf("volume %d not found", id)
	}
	return v, nil
}

// sessionConfigHarness wires one JSON strategy (id 5) for session 7 ->
// SGC 100 -> game config 1, with two bind volumes A (1) and B (2).
func sessionConfigHarness(t *testing.T, patches ...*manman.ConfigurationPatch) (*ConfigurationStrategyHandler, *repository.Repository) {
	t.Helper()
	patchRepo := newFakePatchRepo()
	for _, p := range patches {
		if _, err := patchRepo.Create(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	strategyRepo := &MockStrategyRepo{strategies: []*manman.ConfigurationStrategy{{
		StrategyID:   5,
		GameID:       1,
		Name:         "settings",
		StrategyType: manman.StrategyTypeFileJSON,
		TargetPath:   str("/data/settings.json"),
	}}}
	repo := &repository.Repository{
		Sessions:             &MockSessionRepo{sessions: []*manman.Session{{SessionID: 7, SGCID: 100}}},
		ServerGameConfigs:    &MockSGCRepo{},
		GameConfigs:          &MockGCRepo{},
		ConfigurationPatches: patchRepo,
		GameConfigVolumes: &fakeVolumeGetRepo{vols: map[int64]*manman.GameConfigVolume{
			1: {VolumeID: 1, ConfigID: 1, Name: "vol-a", ContainerPath: "/a", HostSubpath: str("a-sub"), VolumeType: "bind"},
			2: {VolumeID: 2, ConfigID: 1, Name: "vol-b", ContainerPath: "/b", VolumeType: "named"},
		}},
	}
	return NewConfigurationStrategyHandler(strategyRepo), repo
}

func gcPatch(content string, order int) *manman.ConfigurationPatch {
	return &manman.ConfigurationPatch{StrategyID: 5, PatchLevel: manman.PatchLevelGameConfig, EntityID: 1, PatchContent: str(content), PatchOrder: order}
}

func sgcPatch(content string, order int) *manman.ConfigurationPatch {
	return &manman.ConfigurationPatch{StrategyID: 5, PatchLevel: manman.PatchLevelServerGameConfig, EntityID: 100, PatchContent: str(content), PatchOrder: order}
}

func getOnlyConfig(t *testing.T, h *ConfigurationStrategyHandler, repo *repository.Repository) *pb.RenderedConfiguration {
	t.Helper()
	resp, err := h.GetSessionConfiguration(context.Background(), &pb.GetSessionConfigurationRequest{SessionId: 7}, repo)
	if err != nil {
		t.Fatalf("GetSessionConfiguration: %v", err)
	}
	if len(resp.Configurations) != 1 {
		t.Fatalf("expected 1 configuration, got %d", len(resp.Configurations))
	}
	return resp.Configurations[0]
}

func TestGetSessionConfiguration_EmitsOrderedPatches(t *testing.T) {
	p2 := gcPatch(`{"b":2}`, 1)
	p2.PatchFormat = manman.PatchFormatJSONPatch
	h, repo := sessionConfigHarness(t,
		gcPatch(`{"a":1}`, 0),
		p2,
		sgcPatch(`{"c":3}`, 0),
	)
	cfg := getOnlyConfig(t, h, repo)

	if !cfg.OrderedPatches {
		t.Fatal("expected ordered_patches set")
	}
	if len(cfg.Patches) != 3 {
		t.Fatalf("expected 3 patch layers, got %d", len(cfg.Patches))
	}
	want := []struct {
		level, content string
		order          int32
	}{
		{manman.PatchLevelGameConfig, `{"a":1}`, 0},
		{manman.PatchLevelGameConfig, `{"b":2}`, 1},
		{manman.PatchLevelServerGameConfig, `{"c":3}`, 0},
	}
	for i, w := range want {
		got := cfg.Patches[i]
		if got.Level != w.level || got.PatchContent != w.content || got.PatchOrder != w.order {
			t.Errorf("layer %d = {%s %q %d}, want {%s %q %d}", i, got.Level, got.PatchContent, got.PatchOrder, w.level, w.content, w.order)
		}
	}
	if cfg.Patches[1].PatchFormat != manman.PatchFormatJSONPatch {
		t.Errorf("per-patch format lost, got %q", cfg.Patches[1].PatchFormat)
	}
	if cfg.RenderedContent == "" {
		t.Error("rendered_content must stay populated for older hosts")
	}
	if cfg.Target == nil || cfg.Target.RelativePath != "data/settings.json" || cfg.Target.VolumeId != 0 {
		t.Errorf("expected strategy target path when no patch sets one, got %+v", cfg.Target)
	}
}

func TestGetSessionConfiguration_DeploymentTargetWinsOverConfig(t *testing.T) {
	gp := gcPatch(`{"a":1}`, 0)
	gp.VolumeID = i64(1)
	sp := sgcPatch(`{"b":2}`, 0)
	sp.VolumeID = i64(2)
	sp.PathOverride = str("cfg/settings.json")
	h, repo := sessionConfigHarness(t, gp, sp)
	cfg := getOnlyConfig(t, h, repo)

	tg := cfg.Target
	if tg == nil {
		t.Fatal("expected resolved target")
	}
	if tg.VolumeId != 2 || tg.VolumeName != "vol-b" || tg.VolumeType != "named" {
		t.Errorf("deployment volume B should win, got %+v", tg)
	}
	if tg.RelativePath != "cfg/settings.json" || tg.ContainerPath != "/b/cfg/settings.json" {
		t.Errorf("path override not honoured, got rel=%q container=%q", tg.RelativePath, tg.ContainerPath)
	}
	if cfg.Patches[0].VolumeId != 1 || cfg.Patches[1].VolumeId != 2 {
		t.Errorf("per-layer volume ids lost: %+v", cfg.Patches)
	}
}

func TestGetSessionConfiguration_ConfigTargetUsedWhenDeploymentSetsNone(t *testing.T) {
	gp := gcPatch(`{"a":1}`, 0)
	gp.VolumeID = i64(1)
	h, repo := sessionConfigHarness(t, gp, sgcPatch(`{"b":2}`, 0))
	cfg := getOnlyConfig(t, h, repo)

	tg := cfg.Target
	if tg == nil || tg.VolumeId != 1 || tg.VolumeHostSubpath != "a-sub" {
		t.Fatalf("config volume A should be used, got %+v", tg)
	}
	// Strategy path /data/settings.json is outside /a, so only its base name is used.
	if tg.RelativePath != "settings.json" || tg.ContainerPath != "/a/settings.json" {
		t.Errorf("unexpected default path in volume: rel=%q container=%q", tg.RelativePath, tg.ContainerPath)
	}
}
