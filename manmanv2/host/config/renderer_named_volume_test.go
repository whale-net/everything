package config

import (
	"testing"

	pb "github.com/whale-net/everything/manmanv2/protos"
)

func TestNamedVolumeTargetMarksFileForDelivery(t *testing.T) {
	cfg := &pb.RenderedConfiguration{
		StrategyName:   "settings",
		StrategyType:   "file_json",
		TargetPath:     "/game/settings.json",
		OrderedPatches: true,
		Patches:        []*pb.PatchLayer{{Level: "server_game_config", PatchContent: `{"a":1}`, VolumeId: 4}},
		Target: &pb.PatchTarget{
			VolumeId:            4,
			VolumeName:          "savegame",
			VolumeType:          "named",
			VolumeContainerPath: "/game/savegame",
			RelativePath:        "cfg/settings.json",
			ContainerPath:       "/game/savegame/cfg/settings.json",
		},
	}
	f := renderOne(t, cfg, t.TempDir())
	if !f.IsNamedVolumeTarget() {
		t.Fatal("named-volume target not marked for delivery")
	}
	if f.NamedVolume != "savegame" || f.VolumeContainerPath != "/game/savegame" || f.VolumeRelativePath != "cfg/settings.json" {
		t.Errorf("got volume=%q mount=%q rel=%q", f.NamedVolume, f.VolumeContainerPath, f.VolumeRelativePath)
	}
}

func TestNonNamedTargetsNotMarkedForDelivery(t *testing.T) {
	cases := map[string]*pb.PatchTarget{
		"bind volume": {VolumeId: 2, VolumeName: "data", VolumeType: "bind", VolumeContainerPath: "/data", RelativePath: "s.json"},
		"no volume":   {RelativePath: "s.json", ContainerPath: "/s.json"},
		"no target":   nil,
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := &pb.RenderedConfiguration{
				StrategyName:   "settings",
				StrategyType:   "file_json",
				TargetPath:     "/data/s.json",
				OrderedPatches: true,
				Patches:        []*pb.PatchLayer{{Level: "server_game_config", PatchContent: `{"a":1}`}},
				Target:         target,
			}
			if f := renderOne(t, cfg, t.TempDir()); f.IsNamedVolumeTarget() {
				t.Errorf("file marked for named-volume delivery: %+v", f)
			}
		})
	}
}
