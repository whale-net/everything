package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/whale-net/everything/manmanv2/protos"
	"gopkg.in/yaml.v3"
)

func renderOne(t *testing.T, cfg *pb.RenderedConfiguration, dir string) *RenderedFile {
	t.Helper()
	files, err := NewRenderer(nil).RenderConfigurations([]*pb.RenderedConfiguration{cfg}, dir)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	return files[0]
}

func TestOrderedJSONMergePatchesApplyInOrder(t *testing.T) {
	cfg := &pb.RenderedConfiguration{
		StrategyName:   "settings",
		StrategyType:   "file_json",
		TargetPath:     "/data/settings.json",
		BaseContent:    `{"name":"base","slots":4,"keep":true}`,
		OrderedPatches: true,
		// Joined legacy content is deliberately unparseable to prove it is ignored.
		RenderedContent: "{\"name\":\"a\",\"slots\":8}\n{\"name\":\"b\"}",
		Patches: []*pb.PatchLayer{
			{Level: "game_config", PatchContent: `{"name":"a","slots":8}`, PatchFormat: "json_merge_patch"},
			{Level: "server_game_config", PatchContent: `{"name":"b"}`, PatchFormat: "json_merge_patch"},
		},
	}
	f := renderOne(t, cfg, t.TempDir())

	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(f.Content), &doc); err != nil {
		t.Fatalf("rendered JSON does not parse: %v\n%s", err, f.Content)
	}
	if doc["name"] != "b" {
		t.Errorf("later patch should win name, got %v", doc["name"])
	}
	if doc["slots"] != float64(8) {
		t.Errorf("earlier patch value should survive, got %v", doc["slots"])
	}
	if doc["keep"] != true {
		t.Errorf("base value should survive, got %v", doc["keep"])
	}
}

func TestOrderedJSONMixedMergeAndJSONPatch(t *testing.T) {
	cfg := &pb.RenderedConfiguration{
		StrategyName:   "settings",
		StrategyType:   "file_json",
		TargetPath:     "/data/settings.json",
		BaseContent:    `{"name":"base"}`,
		OrderedPatches: true,
		Patches: []*pb.PatchLayer{
			{Level: "game_config", PatchContent: `{"name":"merged","x":1}`, PatchFormat: "json_merge_patch"},
			{Level: "server_game_config", PatchContent: `[{"op":"replace","path":"/name","value":"ops"},{"op":"remove","path":"/x"}]`, PatchFormat: "json_patch"},
		},
	}
	f := renderOne(t, cfg, t.TempDir())
	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(f.Content), &doc); err != nil {
		t.Fatalf("rendered JSON does not parse: %v", err)
	}
	if doc["name"] != "ops" {
		t.Errorf("json_patch applied after merge should win, got %v", doc["name"])
	}
	if _, ok := doc["x"]; ok {
		t.Errorf("x should be removed by later json_patch, got %v", doc)
	}
}

func TestOrderedYAMLPatchesApplyInOrder(t *testing.T) {
	cfg := &pb.RenderedConfiguration{
		StrategyName:   "cfg",
		StrategyType:   "file_yaml",
		TargetPath:     "/data/cfg.yaml",
		BaseContent:    "server:\n  name: base\n  port: 1\n",
		OrderedPatches: true,
		RenderedContent: "server:\n  name: a\n\nserver:\n  name: b\n",
		Patches: []*pb.PatchLayer{
			{Level: "game_config", PatchContent: "server:\n  name: a\n  slots: 8\n"},
			{Level: "server_game_config", PatchContent: "server:\n  name: b\n"},
		},
	}
	f := renderOne(t, cfg, t.TempDir())

	var doc map[string]interface{}
	if err := yaml.Unmarshal([]byte(f.Content), &doc); err != nil {
		t.Fatalf("rendered YAML does not parse: %v\n%s", err, f.Content)
	}
	server, ok := doc["server"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected server map, got %#v", doc["server"])
	}
	if server["name"] != "b" {
		t.Errorf("later patch should win name, got %v", server["name"])
	}
	if server["slots"] != 8 || server["port"] != 1 {
		t.Errorf("earlier patch and base values should survive, got %v", server)
	}
}

func TestPatchTargetVolumeWritesOnlyToResolvedVolume(t *testing.T) {
	// The API resolves config-A/deployment-B to volume B; the host must write
	// only under B's host subfolder.
	dir := t.TempDir()
	cfg := &pb.RenderedConfiguration{
		StrategyName:   "settings",
		StrategyType:   "file_json",
		TargetPath:     "/data/settings.json",
		OrderedPatches: true,
		Patches: []*pb.PatchLayer{
			{Level: "game_config", PatchContent: `{"a":1}`, VolumeId: 1},
			{Level: "server_game_config", PatchContent: `{"b":2}`, VolumeId: 2},
		},
		Target: &pb.PatchTarget{
			VolumeId:            2,
			VolumeName:          "vol-b",
			VolumeType:          "bind",
			VolumeContainerPath: "/b",
			VolumeHostSubpath:   "b-sub",
			RelativePath:        "settings.json",
			ContainerPath:       "/b/settings.json",
		},
	}
	r := NewRenderer(nil)
	files, err := r.RenderConfigurations([]*pb.RenderedConfiguration{cfg}, dir)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("all patches must render into one file, got %d", len(files))
	}
	want := filepath.Join(dir, "b-sub", "settings.json")
	if files[0].HostPath != want {
		t.Errorf("host path = %s, want %s", files[0].HostPath, want)
	}
	if files[0].Path != "/b/settings.json" {
		t.Errorf("container path = %s", files[0].Path)
	}
	if err := r.WriteRenderedFiles(files); err != nil {
		t.Fatalf("write: %v", err)
	}

	var written []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			written = append(written, p)
		}
		return nil
	})
	if len(written) != 1 || written[0] != want {
		t.Errorf("expected only %s written, got %v", want, written)
	}

	var doc map[string]interface{}
	data, _ := os.ReadFile(want)
	if err := json.Unmarshal(data, &doc); err != nil || doc["a"] != float64(1) || doc["b"] != float64(2) {
		t.Errorf("expected both patches merged into B, got %s (%v)", data, err)
	}
}

func TestPatchTargetPathOverrideHonoured(t *testing.T) {
	dir := t.TempDir()
	cfg := &pb.RenderedConfiguration{
		StrategyName:   "settings",
		StrategyType:   "file_json",
		TargetPath:     "/data/settings.json",
		OrderedPatches: true,
		Patches:        []*pb.PatchLayer{{Level: "server_game_config", PatchContent: `{"a":1}`, PathOverride: "conf/custom.json"}},
		Target:         &pb.PatchTarget{RelativePath: "conf/custom.json", ContainerPath: "/conf/custom.json"},
	}
	f := renderOne(t, cfg, dir)
	if want := filepath.Join(dir, "conf", "custom.json"); f.HostPath != want {
		t.Errorf("host path = %s, want %s", f.HostPath, want)
	}
	if f.Path != "/conf/custom.json" {
		t.Errorf("container path = %s", f.Path)
	}
}

func TestPatchTargetRejectsEscapingPath(t *testing.T) {
	cfg := &pb.RenderedConfiguration{
		StrategyName:   "settings",
		StrategyType:   "file_json",
		OrderedPatches: true,
		Target:         &pb.PatchTarget{RelativePath: "../../etc/passwd"},
	}
	if _, err := NewRenderer(nil).RenderConfigurations([]*pb.RenderedConfiguration{cfg}, t.TempDir()); err == nil {
		t.Fatal("expected error for path escaping the data dir")
	}
}

func TestOrderedRenderIsDeterministic(t *testing.T) {
	mk := func() []*pb.RenderedConfiguration {
		return []*pb.RenderedConfiguration{
			{
				StrategyName: "j", StrategyType: "file_json", TargetPath: "/j.json",
				BaseContent: `{"z":1,"a":{"y":2,"b":3},"m":[1,2]}`, OrderedPatches: true,
				Patches: []*pb.PatchLayer{{PatchContent: `{"k":1,"a":{"c":4}}`}, {PatchContent: `{"q":2}`}},
			},
			{
				StrategyName: "y", StrategyType: "file_yaml", TargetPath: "/y.yaml",
				BaseContent: "z: 1\na:\n  y: 2\n  b: 3\n", OrderedPatches: true,
				Patches: []*pb.PatchLayer{{PatchContent: "k: 1\na:\n  c: 4\n"}, {PatchContent: "q: 2\n"}},
			},
		}
	}
	dir := t.TempDir()
	first, err := NewRenderer(nil).RenderConfigurations(mk(), dir)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for i := 0; i < 5; i++ {
		again, err := NewRenderer(nil).RenderConfigurations(mk(), dir)
		if err != nil {
			t.Fatalf("render: %v", err)
		}
		for j := range first {
			if first[j].Content != again[j].Content {
				t.Fatalf("render %d of %s not byte-identical:\n%s\n---\n%s", i, first[j].Path, first[j].Content, again[j].Content)
			}
		}
	}
}
