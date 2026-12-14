package cmd

import (
	"encoding/json"
	"reflect"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/whale-net/everything/tools/app_registry/protos"

)

func TestDiscoverFastFirmwareApp(t *testing.T) {
	root := t.TempDir()
	writeBuildFile(t, root, "dom/board", `
load("//tools/bazel:release.bzl", "release_app")

release_app(
    name = "board",
    app_type = "firmware",
    binary_name = ":board_bin",
    domain = "dom",
    language = "cpp",
    hardware_target = "esp32-test",
)
`)
	apps, err := ListAllAppsFast(root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(apps) != 1 {
		t.Fatalf("expected 1 app, got %d", len(apps))
	}
	a := apps[0]
	if got := determineArtifactKind(a); got != pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE {
		t.Errorf("kind = %v, want FIRMWARE", got)
	}
	if a.HardwareTarget != "esp32-test" {
		t.Errorf("HardwareTarget = %q, want esp32-test", a.HardwareTarget)
	}
	if a.ImageTarget != "" {
		t.Errorf("ImageTarget = %q, want empty", a.ImageTarget)
	}
}

// Non-firmware apps must serialize exactly as before hardware_target existed:
// the field is absent from the manifest JSON, not emitted empty.
func TestDiscoverFastNonFirmwareOutputUnchanged(t *testing.T) {
	root := t.TempDir()
	writeBuildFile(t, root, "dom/api", `
load("//tools/bazel:release.bzl", "release_app")

release_app(
    name = "api",
    app_type = "external-api",
    domain = "dom",
    language = "go",
    port = 8080,
)
`)
	writeBuildFile(t, root, "dom/cli", `
load("//tools/bazel:release.bzl", "release_app")

release_app(
    name = "cli",
    app_type = "cli",
    domain = "dom",
    language = "go",
)
`)
	apps, err := ListAllAppsFast(root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]map[string]any{
		"api": {
			"name": "api", "domain": "dom", "registry": "ghcr.io", "organization": "whale-net",
			"repoName": "dom-api", "version": "latest", "binaryTarget": "//dom/api:api",
			"imageTarget": "//dom/api:api_image", "appType": "external-api", "port": float64(8080),
			"deployUnit": "DEPLOY_UNIT_CHART", "language": "go",
		},
		"cli": {
			"name": "cli", "domain": "dom", "registry": "ghcr.io", "organization": "whale-net",
			"repoName": "dom-cli", "version": "latest", "binaryTarget": "//dom/cli:cli",
			"appType": "cli", "deployUnit": "DEPLOY_UNIT_NONE", "language": "go",
		},
	}
	if len(apps) != len(want) {
		t.Fatalf("got %d apps, want %d", len(apps), len(want))
	}
	for _, a := range apps {
		b, err := protojson.Marshal(a.AppManifest)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want[a.Name]) {
			t.Errorf("%s manifest changed:\n got  %v\n want %v", a.Name, got, want[a.Name])
		}
	}
}
