package server

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// listEnvironmentsDrain follows cursors to the end, returning every key.
func listEnvironmentsDrain(t *testing.T, reg *RegistryClient, token string) []string {
	t.Helper()
	var keys []string
	in := listEnvironmentsIn{}
	for i := 0; ; i++ {
		if i > 100 {
			t.Fatal("cursor never ended")
		}
		out, err := readListEnvironments(discoveryCallerCtx(token), reg, in)
		if err != nil {
			t.Fatalf("list_environments page %d: %v", i, err)
		}
		for _, e := range out.Environments {
			keys = append(keys, e.Key)
		}
		if out.More != (out.NextCursor != "") {
			t.Fatalf("page %d: more=%v next_cursor=%q", i, out.More, out.NextCursor)
		}
		if !out.More {
			return keys
		}
		in.Cursor = out.NextCursor
	}
}

func TestListEnvironmentsExcludesArchivedInRankOrder(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = []*pb.Environment{
		{Key: "prod", DisplayName: "Production", Rank: 30, RequiresApproval: true, AllowedPrincipals: []string{"role:prod"}},
		{Key: "dev", DisplayName: "Development", Rank: 10},
		{Key: "old", Rank: 15, Archived: true},
		{Key: "staging", DisplayName: "Staging", Rank: 20},
	}
	out, err := readListEnvironments(discoveryCallerCtx("tok-listenv"), reg, listEnvironmentsIn{})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, e := range out.Environments {
		keys = append(keys, e.Key)
	}
	if fmt.Sprint(keys) != "[dev staging prod]" {
		t.Fatalf("keys = %v, want [dev staging prod]", keys)
	}
	prod := out.Environments[2]
	if prod.DisplayName != "Production" || prod.Rank != 30 || !prod.RequiresApproval || fmt.Sprint(prod.AllowedPrincipals) != "[role:prod]" {
		t.Errorf("prod entry = %+v", prod)
	}
	if out.More || out.NextCursor != "" {
		t.Errorf("single page reported more=%v cursor=%q", out.More, out.NextCursor)
	}
	if calls := f.Calls(); len(calls) != 1 || calls[0].Method != "ListEnvironments" || calls[0].Auth != "Bearer tok-listenv" {
		t.Errorf("registry calls = %+v, want one ListEnvironments with the caller's token", calls)
	}
}

func TestListEnvironmentsPagesEachEnvironmentExactlyOnce(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	n := MCPPageSize*2 + 7
	var want []string
	for i := range n {
		key := fmt.Sprintf("listenv-%03d", i)
		f.Environments = append(f.Environments, &pb.Environment{Key: key, Rank: int32(i)})
		if i%9 == 4 {
			f.Environments = append(f.Environments, &pb.Environment{Key: key + "-archived", Rank: int32(i), Archived: true})
		}
		want = append(want, key)
	}
	got := listEnvironmentsDrain(t, reg, "tok-listenv")
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("drained %d keys, want %d in rank order exactly once", len(got), len(want))
	}
}

func TestListEnvironmentsRejectsForeignCursor(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	for i := range MCPPageSize + 1 {
		f.Environments = append(f.Environments, &pb.Environment{Key: fmt.Sprintf("listenv-%d", i), Rank: int32(i)})
	}
	foreign := EncodeCursor(GetPromotionToolName, listEnvironmentsFilters{}, CursorState{Offset: 1})
	_, err := readListEnvironments(discoveryCallerCtx("tok-listenv"), reg, listEnvironmentsIn{Cursor: foreign})
	if !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("foreign cursor err = %v, want ErrInvalidCursor", err)
	}
	_, err = readListEnvironments(discoveryCallerCtx("tok-listenv"), reg, listEnvironmentsIn{Cursor: "not-a-cursor"})
	if !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("garbage cursor err = %v, want ErrInvalidCursor", err)
	}
}

func TestListEnvironmentsPropagatesRegistryDenial(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = []*pb.Environment{{Key: "dev"}}
	f.Denied["tok-listenv-denied"] = true
	_, err := readListEnvironments(discoveryCallerCtx("tok-listenv-denied"), reg, listEnvironmentsIn{})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("denied err = %v, want PermissionDenied", err)
	}
}

// A key from list_environments is accepted as promote's environment.
func TestListEnvironmentsKeyRoundTripsToPromotePreview(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = []*pb.Environment{
		{EnvironmentId: "env-listenv-dev", Key: "dev", Rank: 10},
		{EnvironmentId: "env-listenv-stg", Key: "staging", Rank: 20},
	}
	f.Artifacts["art-listenv-1"] = &pb.Artifact{ArtifactId: "art-listenv-1", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		AppId: "app-listenv", Repository: "ghcr.io/whale-net/listenv", Version: "v1.2.3", Digest: "sha256:listenv"}
	out, err := readListEnvironments(discoveryCallerCtx("tok-listenv"), reg, listEnvironmentsIn{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range out.Environments {
		p, err := previewPromote(discoveryCallerCtx("tok-listenv"), reg, promoteIn{
			ArtifactID: "art-listenv-1", Environment: e.Key, IdempotencyKey: "listenv-" + e.Key})
		if err != nil {
			t.Fatalf("promote preview into %q: %v", e.Key, err)
		}
		if p.Environment != e.Key || p.To.Version != "v1.2.3" {
			t.Errorf("preview into %q = %+v", e.Key, p)
		}
	}
	if n := f.CallCount("Promote"); n != len(out.Environments) {
		t.Errorf("Promote calls = %d, want %d dry runs", n, len(out.Environments))
	}
}
