package handlers

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// prodEnvKey is the environment whose promotion history defines the ratchet.
const prodEnvKey = "prod"

// firmwareRatchet is the prod anti-rollback check result for one firmware
// promotion: ratchetBuild is the highest build ever promoted to prod.
type firmwareRatchet struct {
	ratchetBuild int64
	hasRatchet   bool
	below        bool
}

// checkFirmwareRatchet must run inside the transaction that holds
// LockTargetKey for targetKey, so the read and the Promote write are atomic.
// It only reports; enforcement is up to the caller (see gateFirmwareBuild).
func checkFirmwareRatchet(ctx context.Context, r repository.Registry, env repository.Environment, targetKey string, build int64) (firmwareRatchet, error) {
	n, ok, err := r.Promotions().MaxProdPromotedBuild(ctx, targetKey)
	if err != nil {
		return firmwareRatchet{}, err
	}
	return firmwareRatchet{ratchetBuild: n, hasRatchet: ok, below: ok && build < n}, nil
}

// firmwareBuildNumber parses the build number out of a "b<N>" version.
func firmwareBuildNumber(version string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(version, "b"), 10, 64)
	if err != nil || !strings.HasPrefix(version, "b") || n <= 0 {
		return 0, status.Errorf(codes.Internal, "firmware version %q is not of the form b<N>", version)
	}
	return n, nil
}

// gateFirmwareBuild applies the ratchet policy to moving env to build. In prod,
// a build below the ratchet is refused unless acknowledged (ackUsed reports
// that); elsewhere it only yields a warning naming the ratchet build.
func gateFirmwareBuild(ctx context.Context, r repository.Registry, env repository.Environment, targetKey string, build int64, ack bool) (warning string, ackUsed bool, err error) {
	rt, err := checkFirmwareRatchet(ctx, r, env, targetKey, build)
	if err != nil || !rt.below {
		return "", false, err
	}
	if env.Key != prodEnvKey {
		return fmt.Sprintf("build %d is below the prod anti-rollback ratchet (build %d)", build, rt.ratchetBuild), false, nil
	}
	if !ack {
		return "", false, status.Errorf(codes.FailedPrecondition,
			"build %d is below the prod anti-rollback ratchet (build %d); an acknowledged Rollback is the only way down", build, rt.ratchetBuild)
	}
	return "", true, nil
}
