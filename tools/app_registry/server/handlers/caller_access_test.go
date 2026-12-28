package handlers

import (
	"context"
	"testing"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// callerAccessServer returns an EnvironmentServer seeded with dev, stage and
// prod (ranked in that order) plus an archived "qa" environment.
func callerAccessServer(t *testing.T) *EnvironmentServer {
	t.Helper()
	srv := NewEnvironmentServer(fake.New())
	admin := authedCtx()
	for _, e := range []struct {
		key  string
		rank int32
	}{{"prod", 20}, {"dev", 0}, {"qa", 5}, {"stage", 10}} {
		req := upsertReq(e.key)
		req.Rank = e.rank
		if _, err := srv.UpsertEnvironment(admin, req); err != nil {
			t.Fatalf("upsert %s: %v", e.key, err)
		}
	}
	if _, err := srv.ArchiveEnvironment(admin, &pb.ArchiveEnvironmentRequest{Key: "qa", Reason: "retired"}); err != nil {
		t.Fatalf("archive qa: %v", err)
	}
	return srv
}

func callerAccessMap(t *testing.T, resp *pb.GetCallerAccessResponse) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, e := range resp.Environments {
		out[e.EnvironmentKey] = e.CanPromote
	}
	return out
}

func TestGetCallerAccess_PromoterDevOnly(t *testing.T) {
	srv := callerAccessServer(t)
	resp, err := srv.GetCallerAccess(ctxWithRoles(auth.RolePromoterDev), &pb.GetCallerAccessRequest{})
	if err != nil {
		t.Fatalf("GetCallerAccess: %v", err)
	}
	if resp.Subject != "test-user" {
		t.Fatalf("subject = %q, want test-user", resp.Subject)
	}
	if len(resp.Roles) != 1 || resp.Roles[0] != auth.RolePromoterDev {
		t.Fatalf("roles = %v, want [%s]", resp.Roles, auth.RolePromoterDev)
	}
	got := callerAccessMap(t, resp)
	want := map[string]bool{"dev": true, "stage": false, "prod": false}
	if len(got) != len(want) {
		t.Fatalf("environments = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("can_promote[%s] = %v, want %v (all: %v)", k, got[k], v, got)
		}
	}
}

func TestGetCallerAccess_NoRolesIsEmptyNotError(t *testing.T) {
	srv := callerAccessServer(t)
	resp, err := srv.GetCallerAccess(ctxWithRoles(), &pb.GetCallerAccessRequest{})
	if err != nil {
		t.Fatalf("expected no error for a role-less caller, got %v", err)
	}
	if resp.Roles == nil || len(resp.Roles) != 0 {
		t.Fatalf("roles = %#v, want empty non-nil list", resp.Roles)
	}
	if len(resp.Environments) != 3 {
		t.Fatalf("expected 3 environments, got %d", len(resp.Environments))
	}
	for _, e := range resp.Environments {
		if e.CanPromote {
			t.Fatalf("role-less caller can_promote[%s] = true", e.EnvironmentKey)
		}
	}
}

// TestGetCallerAccess_AuthModeNoneDevClaims runs the handler behind the same
// interceptor config server/main.go builds, with GRPC_AUTH_MODE=none.
func TestGetCallerAccess_AuthModeNoneDevClaims(t *testing.T) {
	srv := callerAccessServer(t)
	unary, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:     grpcauth.AuthModeNone,
		DevRoles: auth.AllRoles(),
	})
	if err != nil {
		t.Fatalf("interceptors: %v", err)
	}
	out, err := unary(context.Background(), &pb.GetCallerAccessRequest{}, &grpc.UnaryServerInfo{},
		func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.GetCallerAccess(ctx, req.(*pb.GetCallerAccessRequest))
		})
	if err != nil {
		t.Fatalf("GetCallerAccess under AuthModeNone: %v", err)
	}
	resp := out.(*pb.GetCallerAccessResponse)
	if len(resp.Roles) != len(auth.AllRoles()) {
		t.Fatalf("roles = %v, want every role", resp.Roles)
	}
	for _, e := range resp.Environments {
		if !e.CanPromote {
			t.Fatalf("dev claims can_promote[%s] = false", e.EnvironmentKey)
		}
	}
}

func TestGetCallerAccess_Unauthenticated(t *testing.T) {
	srv := callerAccessServer(t)
	_, err := srv.GetCallerAccess(context.Background(), &pb.GetCallerAccessRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got %v", err)
	}
}

func TestGetCallerAccess_ArchivedExcludedRankOrder(t *testing.T) {
	srv := callerAccessServer(t)
	resp, err := srv.GetCallerAccess(authedCtx(), &pb.GetCallerAccessRequest{})
	if err != nil {
		t.Fatalf("GetCallerAccess: %v", err)
	}
	want := []string{"dev", "stage", "prod"}
	if len(resp.Environments) != len(want) {
		t.Fatalf("environments = %v, want %v", resp.Environments, want)
	}
	for i, k := range want {
		if resp.Environments[i].EnvironmentKey != k {
			t.Fatalf("environments[%d] = %s, want %s", i, resp.Environments[i].EnvironmentKey, k)
		}
	}
}

func TestGetCallerAccess_ForeignRolesFiltered(t *testing.T) {
	srv := callerAccessServer(t)
	ctx := ctxWithRoles("offline_access", auth.RolePromoterProd, "admin", auth.RoleBuilder, auth.RolePromoterProd, "app-registry-promoter-qa")
	resp, err := srv.GetCallerAccess(ctx, &pb.GetCallerAccessRequest{})
	if err != nil {
		t.Fatalf("GetCallerAccess: %v", err)
	}
	want := []string{auth.RoleBuilder, auth.RolePromoterProd}
	if len(resp.Roles) != len(want) || resp.Roles[0] != want[0] || resp.Roles[1] != want[1] {
		t.Fatalf("roles = %v, want %v (sorted, deduplicated, recognised only)", resp.Roles, want)
	}
	got := callerAccessMap(t, resp)
	if !got["prod"] || got["dev"] || got["stage"] {
		t.Fatalf("can_promote = %v, want prod only", got)
	}
}

// A promoter role for any listed (non-archived) environment is recognised,
// so roles and can_promote agree beyond dev/stage/prod.
func TestGetCallerAccess_NonStandardEnvPromoterRole(t *testing.T) {
	srv := NewEnvironmentServer(fake.New())
	admin := authedCtx()
	for _, k := range []string{"dev", "qa", "legacy"} {
		if _, err := srv.UpsertEnvironment(admin, upsertReq(k)); err != nil {
			t.Fatalf("upsert %s: %v", k, err)
		}
	}
	if _, err := srv.ArchiveEnvironment(admin, &pb.ArchiveEnvironmentRequest{Key: "legacy", Reason: "retired"}); err != nil {
		t.Fatalf("archive legacy: %v", err)
	}
	ctx := ctxWithRoles(auth.PromoterRole("qa"), auth.PromoterRole("legacy"), auth.PromoterRole("nope"))
	resp, err := srv.GetCallerAccess(ctx, &pb.GetCallerAccessRequest{})
	if err != nil {
		t.Fatalf("GetCallerAccess: %v", err)
	}
	if len(resp.Roles) != 1 || resp.Roles[0] != auth.PromoterRole("qa") {
		t.Fatalf("roles = %v, want [%s] (archived/unknown env promoter roles filtered)", resp.Roles, auth.PromoterRole("qa"))
	}
	got := callerAccessMap(t, resp)
	if len(got) != 2 || !got["qa"] || got["dev"] {
		t.Fatalf("can_promote = %v, want qa only among dev, qa", got)
	}
}

func TestPromoterRole_MatchesStaticRoles(t *testing.T) {
	for env, want := range map[string]string{"dev": auth.RolePromoterDev, "stage": auth.RolePromoterStage, "prod": auth.RolePromoterProd} {
		if got := auth.PromoterRole(env); got != want {
			t.Fatalf("PromoterRole(%q) = %q, want %q", env, got, want)
		}
	}
}
