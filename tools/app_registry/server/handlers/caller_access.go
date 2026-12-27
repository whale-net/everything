package handlers

import (
	"context"
	"sort"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
)

// GetCallerAccess reports the caller's recognised roles and, per
// non-archived environment, whether Promote's role check would pass.
func (s *EnvironmentServer) GetCallerAccess(ctx context.Context, req *pb.GetCallerAccessRequest) (*pb.GetCallerAccessResponse, error) {
	if err := auth.RequireAuthenticated(ctx); err != nil {
		return nil, err
	}
	claims, _ := grpcauth.ClaimsFromContext(ctx)

	envs, err := s.repo.Environments().List(ctx, false)
	if err != nil {
		return nil, mapRepoErr(err)
	}

	access := make([]*pb.EnvironmentAccess, 0, len(envs))
	for _, env := range envs {
		access = append(access, &pb.EnvironmentAccess{
			EnvironmentKey: env.Key,
			// Same call Promote makes, so the two can never disagree.
			CanPromote: auth.RequirePromoter(ctx, env.Key) == nil,
		})
	}

	return &pb.GetCallerAccessResponse{
		Subject:      claims.Subject,
		Roles:        recognisedRoles(claims.Roles),
		Environments: access,
	}, nil
}

// recognisedRoles keeps only roles auth.AllRoles defines, deduplicated and
// sorted; never nil so a role-less caller gets an empty list.
func recognisedRoles(held []string) []string {
	known := make(map[string]bool)
	for _, r := range auth.AllRoles() {
		known[r] = true
	}
	seen := make(map[string]bool)
	out := []string{}
	for _, r := range held {
		if known[r] && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}
