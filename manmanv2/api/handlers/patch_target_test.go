package handlers

import (
	"context"
	"fmt"
	"testing"

	manman "github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakePatchRepo is an in-memory ConfigurationPatchRepository that counts writes.
type fakePatchRepo struct {
	patches map[int64]*manman.ConfigurationPatch
	nextID  int64
	writes  int
}

func newFakePatchRepo() *fakePatchRepo {
	return &fakePatchRepo{patches: map[int64]*manman.ConfigurationPatch{}, nextID: 1}
}

func clonePatch(p *manman.ConfigurationPatch) *manman.ConfigurationPatch {
	c := *p
	if p.VolumeID != nil {
		v := *p.VolumeID
		c.VolumeID = &v
	}
	if p.PathOverride != nil {
		s := *p.PathOverride
		c.PathOverride = &s
	}
	return &c
}

func (r *fakePatchRepo) Create(_ context.Context, p *manman.ConfigurationPatch) (*manman.ConfigurationPatch, error) {
	r.writes++
	c := clonePatch(p)
	c.PatchID = r.nextID
	r.nextID++
	r.patches[c.PatchID] = c
	return clonePatch(c), nil
}

func (r *fakePatchRepo) Get(_ context.Context, id int64) (*manman.ConfigurationPatch, error) {
	p, ok := r.patches[id]
	if !ok {
		return nil, fmt.Errorf("patch %d not found", id)
	}
	return clonePatch(p), nil
}

func (r *fakePatchRepo) GetByStrategyAndEntity(ctx context.Context, s int64, l string, e int64) (*manman.ConfigurationPatch, error) {
	ps, _ := r.ListByStrategyAndEntity(ctx, s, l, e)
	if len(ps) == 0 {
		return nil, fmt.Errorf("not found")
	}
	return ps[0], nil
}

func (r *fakePatchRepo) ListByStrategyAndEntity(_ context.Context, s int64, l string, e int64) ([]*manman.ConfigurationPatch, error) {
	var out []*manman.ConfigurationPatch
	for id := int64(1); id < r.nextID; id++ {
		p, ok := r.patches[id]
		if ok && p.StrategyID == s && p.PatchLevel == l && p.EntityID == e {
			out = append(out, clonePatch(p))
		}
	}
	return out, nil
}

func (r *fakePatchRepo) List(_ context.Context, s *int64, l *string, e *int64) ([]*manman.ConfigurationPatch, error) {
	var out []*manman.ConfigurationPatch
	for id := int64(1); id < r.nextID; id++ {
		p, ok := r.patches[id]
		if !ok || (s != nil && p.StrategyID != *s) || (l != nil && p.PatchLevel != *l) || (e != nil && p.EntityID != *e) {
			continue
		}
		out = append(out, clonePatch(p))
	}
	return out, nil
}

func (r *fakePatchRepo) Update(_ context.Context, p *manman.ConfigurationPatch) error {
	if _, ok := r.patches[p.PatchID]; !ok {
		return fmt.Errorf("patch %d not found", p.PatchID)
	}
	r.writes++
	r.patches[p.PatchID] = clonePatch(p)
	return nil
}

func (r *fakePatchRepo) Delete(_ context.Context, id int64) error {
	r.writes++
	delete(r.patches, id)
	return nil
}

func i64(v int64) *int64    { return &v }
func str(v string) *string { return &v }

func TestCreateConfigurationPatch_TargetRoundTripsThroughList(t *testing.T) {
	ctx := context.Background()
	h := NewConfigurationPatchHandler(newFakePatchRepo())

	created, err := h.CreateConfigurationPatch(ctx, &pb.CreateConfigurationPatchRequest{
		StrategyId:   3,
		PatchLevel:   "game_config",
		EntityId:     42,
		PatchContent: "  key: value\n",
		PatchFormat:  "yaml",
		VolumeId:     i64(9),
		PathOverride: str("cfg/server.yaml"),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.GetPatch().GetVolumeId() != 9 || created.GetPatch().GetPathOverride() != "cfg/server.yaml" {
		t.Errorf("create response target = (%d, %q), want (9, %q)",
			created.GetPatch().GetVolumeId(), created.GetPatch().GetPathOverride(), "cfg/server.yaml")
	}

	listed, err := h.ListConfigurationPatches(ctx, &pb.ListConfigurationPatchesRequest{
		StrategyId: i64(3), PatchLevel: str("game_config"), EntityId: i64(42),
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listed.GetPatches()) != 1 {
		t.Fatalf("list returned %d patches, want 1", len(listed.GetPatches()))
	}
	got := listed.GetPatches()[0]
	if got.GetVolumeId() != 9 {
		t.Errorf("listed volume_id = %d, want 9", got.GetVolumeId())
	}
	if got.GetPathOverride() != "cfg/server.yaml" {
		t.Errorf("listed path_override = %q, want %q", got.GetPathOverride(), "cfg/server.yaml")
	}
}

func TestCreateConfigurationPatch_ConflictingTargetRejectedWithoutWrite(t *testing.T) {
	ctx := context.Background()
	repo := newFakePatchRepo()
	h := NewConfigurationPatchHandler(repo)

	base := func(vol int64, path string) *pb.CreateConfigurationPatchRequest {
		return &pb.CreateConfigurationPatchRequest{
			StrategyId: 3, PatchLevel: "game_config", EntityId: 42,
			PatchContent: "a: 1", PatchFormat: "yaml",
			VolumeId: i64(vol), PathOverride: str(path),
		}
	}
	if _, err := h.CreateConfigurationPatch(ctx, base(9, "cfg/a.yaml")); err != nil {
		t.Fatalf("first create: %v", err)
	}

	cases := []struct {
		name string
		req  *pb.CreateConfigurationPatchRequest
	}{
		{"different volume", base(10, "cfg/a.yaml")},
		{"different path", base(9, "cfg/b.yaml")},
		{"unset target", &pb.CreateConfigurationPatchRequest{
			StrategyId: 3, PatchLevel: "game_config", EntityId: 42, PatchContent: "b: 2", PatchFormat: "yaml",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writes := repo.writes
			_, err := h.CreateConfigurationPatch(ctx, tc.req)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("code = %v (err %v), want InvalidArgument", status.Code(err), err)
			}
			if repo.writes != writes || len(repo.patches) != 1 {
				t.Errorf("rejected create wrote to repo: writes %d->%d, patches=%d", writes, repo.writes, len(repo.patches))
			}
		})
	}

	// Same target on the same file+level, or a different level/entity, is allowed.
	if _, err := h.CreateConfigurationPatch(ctx, base(9, "cfg/a.yaml")); err != nil {
		t.Errorf("matching target rejected: %v", err)
	}
	other := base(10, "cfg/b.yaml")
	other.PatchLevel = "server_game_config"
	if _, err := h.CreateConfigurationPatch(ctx, other); err != nil {
		t.Errorf("different level rejected: %v", err)
	}
}

func TestUpdateConfigurationPatch_TargetSetAndConflictRejected(t *testing.T) {
	ctx := context.Background()
	repo := newFakePatchRepo()
	h := NewConfigurationPatchHandler(repo)

	mk := func() int64 {
		r, err := h.CreateConfigurationPatch(ctx, &pb.CreateConfigurationPatchRequest{
			StrategyId: 3, PatchLevel: "game_config", EntityId: 42,
			PatchContent: "a: 1", PatchFormat: "yaml",
			VolumeId: i64(9), PathOverride: str("cfg/a.yaml"),
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		return r.GetPatch().GetPatchId()
	}
	first := mk()

	// Sole patch: retargeting is allowed and persisted; unset fields keep the target.
	if _, err := h.UpdateConfigurationPatch(ctx, &pb.UpdateConfigurationPatchRequest{
		PatchId: first, PatchContent: "a: 2", PatchFormat: "yaml", VolumeId: i64(11),
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ := repo.Get(ctx, first)
	if got.VolumeID == nil || *got.VolumeID != 11 || got.PathOverride == nil || *got.PathOverride != "cfg/a.yaml" {
		t.Fatalf("after update target = (%v, %v), want (11, cfg/a.yaml)", got.VolumeID, got.PathOverride)
	}

	// Add a sibling with the matching target, then try to diverge one of them.
	sibling, err := h.CreateConfigurationPatch(ctx, &pb.CreateConfigurationPatchRequest{
		StrategyId: 3, PatchLevel: "game_config", EntityId: 42,
		PatchContent: "b: 1", PatchFormat: "yaml",
		VolumeId: i64(11), PathOverride: str("cfg/a.yaml"),
	})
	if err != nil {
		t.Fatalf("sibling create: %v", err)
	}
	writes := repo.writes
	_, err = h.UpdateConfigurationPatch(ctx, &pb.UpdateConfigurationPatchRequest{
		PatchId: sibling.GetPatch().GetPatchId(), PatchContent: "b: 2", PatchFormat: "yaml",
		PathOverride: str("cfg/other.yaml"),
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("code = %v (err %v), want InvalidArgument", status.Code(err), err)
	}
	if repo.writes != writes {
		t.Errorf("rejected update wrote to repo")
	}
	unchanged, _ := repo.Get(ctx, sibling.GetPatch().GetPatchId())
	if unchanged.PatchContent == nil || *unchanged.PatchContent != "b: 1" || *unchanged.PathOverride != "cfg/a.yaml" {
		t.Errorf("rejected update mutated stored patch: %+v", unchanged)
	}
}
