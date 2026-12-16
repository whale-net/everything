package handlers

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// firmwareRatchet is the prod anti-rollback check result for one firmware
// promotion: ratchetBuild is the highest build ever promoted to prod.
type firmwareRatchet struct {
	ratchetBuild int64
	hasRatchet   bool
	below        bool
}

// checkFirmwareRatchet must run inside the transaction that holds
// LockTargetKey for targetKey, so the read and the Promote write are atomic.
func checkFirmwareRatchet(ctx context.Context, r repository.Registry, env repository.Environment, targetKey string, build int64) (firmwareRatchet, error) {
	// TODO(implementation): MaxProdPromotedBuild comparison, prod vs dev rules.
	return firmwareRatchet{}, status.Error(codes.Unimplemented, "firmware ratchet not implemented")
}
