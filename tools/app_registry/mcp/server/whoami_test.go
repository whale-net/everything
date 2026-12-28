package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

func whoamiFakeEnvs() []*pb.Environment {
	return []*pb.Environment{
		{EnvironmentId: "env-whoami-dev", Key: "dev", Rank: 0},
		{EnvironmentId: "env-whoami-stage", Key: "stage", Rank: 10},
		{EnvironmentId: "env-whoami-prod", Key: "prod", Rank: 20},
	}
}

func TestWhoamiPassesRolesAndCanPromoteThrough(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = whoamiFakeEnvs()
	f.CallerAccess = map[string]*pb.GetCallerAccessResponse{
		"tok-whoami-alice": {Subject: "alice", Roles: []string{"app-registry-builder", "app-registry-promoter-stage"},
			Environments: []*pb.EnvironmentAccess{
				{EnvironmentKey: "dev"}, {EnvironmentKey: "stage", CanPromote: true}, {EnvironmentKey: "prod"}}},
	}
	out, err := readWhoami(discoveryCallerCtx("tok-whoami-alice"), reg, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if out.Subject != "alice" || strings.Join(out.Roles, ",") != "app-registry-builder,app-registry-promoter-stage" {
		t.Errorf("whoami = %+v", out)
	}
	want := []whoamiEnvironment{{"dev", false}, {"stage", true}, {"prod", false}}
	if len(out.Environments) != len(want) {
		t.Fatalf("environments = %+v, want %+v", out.Environments, want)
	}
	for i, w := range want {
		if out.Environments[i] != w {
			t.Errorf("environments[%d] = %+v, want %+v", i, out.Environments[i], w)
		}
	}
	calls := f.Calls()
	if len(calls) != 1 || calls[0].Method != "GetCallerAccess" || calls[0].Auth != "Bearer tok-whoami-alice" {
		t.Fatalf("registry calls = %+v, want one GetCallerAccess with the caller's bearer", calls)
	}
}

func TestWhoamiNoRolesIsEmptyListNotError(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = whoamiFakeEnvs()
	f.CallerAccess = map[string]*pb.GetCallerAccessResponse{"tok-whoami-norole": {Subject: "norole"}}
	out, err := readWhoami(discoveryCallerCtx("tok-whoami-norole"), reg, "")
	if err != nil {
		t.Fatalf("role-less caller: %v", err)
	}
	if out.Subject != "norole" {
		t.Errorf("subject = %q, want the registry's when the MCP has none", out.Subject)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"roles":[]`) || !strings.Contains(string(b), `"environments":[]`) {
		t.Errorf("whoami JSON = %s, want roles and environments as [] not null", b)
	}
}

func TestWhoamiRegistryDenialPropagates(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*discoveryFakeRegistry)
		want codes.Code
	}{
		{"unauthenticated", func(f *discoveryFakeRegistry) {
			f.CallerAccessErr = status.Error(codes.Unauthenticated, "token expired")
		}, codes.Unauthenticated},
		{"permission denied", func(f *discoveryFakeRegistry) { f.Denied["tok-whoami-denied"] = true }, codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, reg := newDiscoveryFakeRegistry(t)
			tc.set(f)
			_, err := readWhoami(discoveryCallerCtx("tok-whoami-denied"), reg, "x")
			if status.Code(err) != tc.want {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// Without a caller token the RPC never leaves the MCP.
func TestWhoamiNoServiceAccountFallback(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	if _, err := readWhoami(context.Background(), reg, ""); err == nil {
		t.Fatal("whoami without a caller token succeeded")
	}
	if n := len(f.Calls()); n != 0 {
		t.Fatalf("registry called %d times without a caller token", n)
	}
}

func TestWhoamiEnvironmentKeyRoundTripsToPromotePreview(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = whoamiFakeEnvs()
	f.Artifacts["art-whoami-1"] = &pb.Artifact{ArtifactId: "art-whoami-1", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		AppId: "app-whoami", Repository: "ghcr.io/whale-net/whoami", Version: "v0.4.0", Digest: "sha256:whoami"}
	out, err := readWhoami(discoveryCallerCtx("tok-whoami-rt"), reg, "rt")
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Environments) != 3 {
		t.Fatalf("environments = %+v", out.Environments)
	}
	for _, e := range out.Environments {
		p, err := previewPromote(discoveryCallerCtx("tok-whoami-rt"), reg, promoteIn{
			ArtifactID: "art-whoami-1", Environment: e.Key, IdempotencyKey: "whoami-" + e.Key})
		if err != nil {
			t.Fatalf("promote preview into %q: %v", e.Key, err)
		}
		if p.Environment != e.Key || p.To.Version != "v0.4.0" {
			t.Errorf("preview into %q = %+v", e.Key, p)
		}
	}
}
