package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// fakePatchScopeRepo stores one scope in memory; a save with unchanged
// patches keeps the version, mirroring the repository's no-op contract.
type fakePatchScopeRepo struct {
	version   int64
	patches   []*manman.ConfigurationPatch
	saveErr   error
	saveCalls int
	lastMeta  repository.ScopeSaveMeta
}

func (r *fakePatchScopeRepo) LoadPatchScope(_ context.Context, key repository.PatchScopeKey) (*repository.PatchScope, error) {
	return &repository.PatchScope{Key: key, Version: r.version, Patches: r.patches}, nil
}

func (r *fakePatchScopeRepo) SavePatchScope(_ context.Context, key repository.PatchScopeKey, patches []*manman.ConfigurationPatch, meta repository.ScopeSaveMeta) (*repository.PatchScope, error) {
	r.saveCalls++
	r.lastMeta = meta
	if r.saveErr != nil {
		return nil, r.saveErr
	}
	if meta.ExpectedVersion != r.version {
		return nil, &repository.ErrScopeConflict{Current: r.version, SavedBy: "bob"}
	}
	if !samePatches(r.patches, patches) {
		r.version++
		r.patches = patches
	}
	return &repository.PatchScope{Key: key, Version: r.version, Patches: r.patches}, nil
}

func samePatches(a, b []*manman.ConfigurationPatch) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !reflect.DeepEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

type fakeScopeStrategyRepo struct {
	repository.ConfigurationStrategyRepository
	strategy *manman.ConfigurationStrategy
}

func (r *fakeScopeStrategyRepo) Get(_ context.Context, id int64) (*manman.ConfigurationStrategy, error) {
	if r.strategy == nil || r.strategy.StrategyID != id {
		return nil, pgx.ErrNoRows
	}
	return r.strategy, nil
}

func newScopeHandler(strategyType string) (*ConfigurationPatchScopeHandler, *fakePatchScopeRepo, *fakeScopeStrategyRepo) {
	repo := &fakePatchScopeRepo{}
	strategies := &fakeScopeStrategyRepo{strategy: &manman.ConfigurationStrategy{StrategyID: 1, StrategyType: strategyType}}
	return NewConfigurationPatchScopeHandler(repo, strategies), repo, strategies
}

func saveReq(version int64, patches ...*pb.ScopedConfigurationPatch) *pb.SaveConfigurationPatchScopeRequest {
	return &pb.SaveConfigurationPatchScopeRequest{
		StrategyId: 1, Level: manman.PatchLevelGameConfig, EntityId: 2,
		ExpectedVersion: version, Patches: patches,
	}
}

func TestSavePatchScope_UnparseableContentRejectedWithoutWrite(t *testing.T) {
	cases := []struct {
		name, strategyType, content string
	}{
		{"json", manman.StrategyTypeFileJSON, `{"a": 1,`},
		{"yaml", manman.StrategyTypeFileYAML, "a: [1, 2\nb: c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, repo, _ := newScopeHandler(tc.strategyType)
			_, err := h.SaveConfigurationPatchScope(context.Background(), saveReq(0,
				&pb.ScopedConfigurationPatch{PatchContent: tc.content},
			))
			st := status.Convert(err)
			if st.Code() != codes.InvalidArgument {
				t.Fatalf("code = %v, want InvalidArgument (err=%v)", st.Code(), err)
			}
			if repo.saveCalls != 0 {
				t.Errorf("SavePatchScope called %d times, want 0", repo.saveCalls)
			}
			var br *errdetails.BadRequest
			for _, d := range st.Details() {
				if v, ok := d.(*errdetails.BadRequest); ok {
					br = v
				}
			}
			if br == nil || len(br.FieldViolations) != 1 || br.FieldViolations[0].Field != "patches[0].patch_content" {
				t.Errorf("BadRequest detail = %v, want one violation on patches[0].patch_content", br)
			}
		})
	}
}

func TestSavePatchScope_DisabledUnparseablePatchAllowed(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileJSON)
	_, err := h.SaveConfigurationPatchScope(context.Background(), saveReq(0,
		&pb.ScopedConfigurationPatch{PatchContent: `{"a":`, Disabled: true},
	))
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if repo.saveCalls != 1 {
		t.Errorf("saveCalls = %d, want 1", repo.saveCalls)
	}
}

func TestSavePatchScope_ConflictingTargetsRejectedWithoutWrite(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileINI)
	_, err := h.SaveConfigurationPatchScope(context.Background(), saveReq(0,
		&pb.ScopedConfigurationPatch{PatchContent: "a=1", VolumeId: 5},
		&pb.ScopedConfigurationPatch{PatchContent: "b=2", PatchOrder: 1},
		&pb.ScopedConfigurationPatch{PatchContent: "c=3", PatchOrder: 2, VolumeId: 6},
	))
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument (err=%v)", got, err)
	}
	if repo.saveCalls != 0 {
		t.Errorf("SavePatchScope called %d times, want 0", repo.saveCalls)
	}
}

func TestSavePatchScope_UnknownKeysAreWarnings(t *testing.T) {
	h, repo, strategies := newScopeHandler(manman.StrategyTypeFileJSON)
	base := `{"known": 1}`
	strategies.strategy.BaseTemplate = &base
	resp, err := h.SaveConfigurationPatchScope(context.Background(), saveReq(0,
		&pb.ScopedConfigurationPatch{PatchContent: `{"known": 2, "mystery": 3}`},
	))
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if repo.saveCalls != 1 {
		t.Errorf("saveCalls = %d, want 1", repo.saveCalls)
	}
	if len(resp.Warnings) == 0 {
		t.Errorf("warnings empty, want an unknown-key warning")
	}
}

func TestSavePatchScope_StaleVersionMapsToFailedPrecondition(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileINI)
	content := "x=1"
	stored := []*manman.ConfigurationPatch{{PatchID: 9, StrategyID: 1, PatchContent: &content}}
	snap, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	repo.saveErr = &repository.ErrScopeConflict{Current: 3, SavedBy: "bob", SavedAt: time.Unix(1700000000, 0), Snapshot: snap}

	_, err = h.SaveConfigurationPatchScope(context.Background(), saveReq(2,
		&pb.ScopedConfigurationPatch{PatchContent: "y=2"},
	))
	st := status.Convert(err)
	if st.Code() != codes.FailedPrecondition {
		t.Fatalf("code = %v, want FailedPrecondition (err=%v)", st.Code(), err)
	}
	var conflict *pb.ScopeConflict
	for _, d := range st.Details() {
		if v, ok := d.(*pb.ScopeConflict); ok {
			conflict = v
		}
	}
	if conflict == nil {
		t.Fatalf("no ScopeConflict detail in %v", st.Details())
	}
	if conflict.CurrentVersion != 3 || conflict.SavedBy != "bob" || conflict.SavedAt != 1700000000 {
		t.Errorf("conflict = %v, want version 3 by bob at 1700000000", conflict)
	}
	ps := conflict.GetPatchScope()
	if ps == nil || len(ps.Patches) != 1 || ps.Patches[0].PatchContent != "x=1" || ps.Patches[0].PatchId != 9 {
		t.Errorf("conflict current content = %v, want the stored patch", ps)
	}
}

func TestSavePatchScope_RepoFailureIsRetryable(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileINI)
	repo.saveErr = errors.New("connection reset")
	_, err := h.SaveConfigurationPatchScope(context.Background(), saveReq(0,
		&pb.ScopedConfigurationPatch{PatchContent: "a=1"},
	))
	if got := status.Code(err); got != codes.Unavailable {
		t.Fatalf("code = %v, want Unavailable (err=%v)", got, err)
	}
	if repo.version != 0 || repo.patches != nil {
		t.Errorf("scope changed after failed save: version=%d patches=%v", repo.version, repo.patches)
	}
}

func TestSavePatchScope_UnknownStrategyNotFound(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileINI)
	req := saveReq(0)
	req.StrategyId = 77
	_, err := h.SaveConfigurationPatchScope(context.Background(), req)
	if got := status.Code(err); got != codes.NotFound {
		t.Fatalf("code = %v, want NotFound", got)
	}
	if repo.saveCalls != 0 {
		t.Errorf("saveCalls = %d, want 0", repo.saveCalls)
	}
}

func TestSavePatchScope_InvalidLevelRejected(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileINI)
	req := saveReq(0)
	req.Level = "game"
	_, err := h.SaveConfigurationPatchScope(context.Background(), req)
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("code = %v, want InvalidArgument", got)
	}
	if repo.saveCalls != 0 {
		t.Errorf("saveCalls = %d, want 0", repo.saveCalls)
	}
}

func TestSavePatchScope_WhitespacePreservedRoundTrip(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileINI)
	content := "\n  \tkey = value  \r\n\n"
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(callerIdentityHeader, "alice"))
	in := &pb.ScopedConfigurationPatch{
		PatchContent: content, Label: "lbl", Disabled: true,
		VolumeId: 5, PathOverride: "cfg/x.ini",
	}
	if _, err := h.SaveConfigurationPatchScope(ctx, saveReq(0, in)); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got := repo.lastMeta.SavedBy; got != "alice" {
		t.Errorf("SavedBy = %q, want alice", got)
	}
	resp, err := h.GetConfigurationPatchScope(context.Background(), &pb.GetConfigurationPatchScopeRequest{
		StrategyId: 1, Level: manman.PatchLevelGameConfig, EntityId: 2,
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(resp.Scope.Patches) != 1 {
		t.Fatalf("patches = %d, want 1", len(resp.Scope.Patches))
	}
	got := resp.Scope.Patches[0]
	if got.PatchContent != content {
		t.Errorf("content = %q, want %q", got.PatchContent, content)
	}
	if got.Label != "lbl" || !got.Disabled || got.VolumeId != 5 || got.PathOverride != "cfg/x.ini" {
		t.Errorf("patch = %v, want label/disabled/target preserved", got)
	}
	if resp.Scope.Version != 1 {
		t.Errorf("version = %d, want 1", resp.Scope.Version)
	}
}

func TestSavePatchScope_NoOpSaveKeepsVersion(t *testing.T) {
	h, repo, _ := newScopeHandler(manman.StrategyTypeFileINI)
	p := &pb.ScopedConfigurationPatch{PatchContent: "a=1"}
	first, err := h.SaveConfigurationPatchScope(context.Background(), saveReq(0, p))
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	second, err := h.SaveConfigurationPatchScope(context.Background(), saveReq(first.Scope.Version, p))
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if second.Scope.Version != first.Scope.Version {
		t.Errorf("version = %d after no-op save, want %d", second.Scope.Version, first.Scope.Version)
	}
	if repo.lastMeta.ExpectedVersion != first.Scope.Version {
		t.Errorf("ExpectedVersion passed = %d, want %d", repo.lastMeta.ExpectedVersion, first.Scope.Version)
	}
}
