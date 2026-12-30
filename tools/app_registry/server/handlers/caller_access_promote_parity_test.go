package handlers

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
)

// promoteAllowed reports whether Promote's authorization let ctx through;
// the unknown artifact fails the call downstream when it does.
func promoteAllowed(ctx context.Context, srv *PromotionServer, env string) bool {
	_, err := srv.Promote(ctx, &pb.PromoteRequest{EnvironmentKey: env, ArtifactId: "parity-missing",
		Reason: "parity", IdempotencyKey: "parity-" + env})
	c := status.Code(err)
	return c != codes.PermissionDenied && c != codes.Unauthenticated
}

// GetCallerAccess's can_promote must agree with Promote for the same caller.
func TestGetCallerAccess_CanPromoteMatchesPromote(t *testing.T) {
	repo := fake.New()
	envSrv := NewEnvironmentServer(repo)
	for _, e := range []struct {
		key  string
		rank int32
	}{{"dev", 0}, {"qa", 5}, {"stage", 10}, {"prod", 20}} {
		req := upsertReq(e.key)
		req.Rank = e.rank
		if _, err := envSrv.UpsertEnvironment(authedCtx(), req); err != nil {
			t.Fatalf("upsert %s: %v", e.key, err)
		}
	}
	promoSrv := NewPromotionServer(repo, nil, nil)

	check := func(t *testing.T, ctx context.Context) {
		t.Helper()
		resp, err := envSrv.GetCallerAccess(ctx, &pb.GetCallerAccessRequest{})
		if err != nil {
			t.Fatalf("GetCallerAccess: %v", err)
		}
		if len(resp.Environments) != 4 {
			t.Fatalf("environments = %v", resp.Environments)
		}
		held := map[string]bool{}
		for _, r := range resp.Roles {
			held[r] = true
		}
		for _, e := range resp.Environments {
			if e.CanPromote && !held[auth.PromoterRole(e.EnvironmentKey)] {
				t.Errorf("%s: can_promote true but roles %v omit %s", e.EnvironmentKey, resp.Roles, auth.PromoterRole(e.EnvironmentKey))
			}
			if got := promoteAllowed(ctx, promoSrv, e.EnvironmentKey); got != e.CanPromote {
				t.Errorf("%s: can_promote = %v but Promote allowed = %v", e.EnvironmentKey, e.CanPromote, got)
			}
		}
	}

	for name, roles := range map[string][]string{
		"no roles":      nil,
		"builder":       {auth.RoleBuilder},
		"promoter-dev":  {auth.RolePromoterDev},
		"promoter-prod": {auth.RolePromoterProd},
		"every role":    auth.AllRoles(),
		"promoter-qa":   {auth.PromoterRole("qa")},
		"foreign roles": {"admin", "app-registry-promoter-nope"},
	} {
		t.Run(name, func(t *testing.T) { check(t, ctxWithRoles(roles...)) })
	}

	// AuthModeNone dev claims, injected by the same interceptor server/main.go uses.
	t.Run("auth mode none", func(t *testing.T) {
		unary, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
			Mode: grpcauth.AuthModeNone, DevRoles: auth.AllRoles(),
		})
		if err != nil {
			t.Fatalf("interceptors: %v", err)
		}
		_, err = unary(context.Background(), nil, &grpc.UnaryServerInfo{},
			func(ctx context.Context, _ interface{}) (interface{}, error) {
				check(t, ctx)
				return nil, nil
			})
		if err != nil {
			t.Fatal(err)
		}
	})
}
