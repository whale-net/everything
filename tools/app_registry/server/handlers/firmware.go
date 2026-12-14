package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// firmwareVersion is the artifact version string for a firmware build number.
func firmwareVersion(build int64) string { return fmt.Sprintf("b%d", build) }

// validateFirmwareRequest checks every caller-supplied provenance field except
// the optional trust-anchor marker, naming the field and build number.
func validateFirmwareRequest(req *pb.RecordFirmwareArtifactRequest) error {
	if d, n, ok := strings.Cut(req.Owner, "/"); !ok || d == "" || n == "" || strings.Contains(n, "/") {
		return status.Errorf(codes.InvalidArgument, "owner %q must be of the form <domain>/<app>", req.Owner)
	}
	if req.BuildNumber <= 0 {
		return status.Errorf(codes.InvalidArgument, "build_number must be positive (got %d)", req.BuildNumber)
	}
	b := req.BuildNumber
	missing := func(field string) error {
		return status.Errorf(codes.InvalidArgument, "%s is required for build %d", field, b)
	}
	switch {
	case req.GitCommit == "":
		return missing("git_commit")
	case req.SignatureDigest == "":
		return missing("signature_digest")
	case req.KeySlotId == "":
		return missing("key_slot_id")
	case req.Channel == "":
		return missing("channel")
	case req.HardwareTarget == "":
		return missing("hardware_target")
	case req.ImageSize <= 0:
		return missing("image_size")
	case req.ImageSha256 == "":
		return missing("image_sha256")
	case req.StorageBucket == "":
		return missing("storage_bucket")
	case req.StorageKey == "":
		return missing("storage_key")
	}
	if strings.EqualFold(req.Channel, "dev") {
		return status.Errorf(codes.InvalidArgument, "channel %q is not publishable for build %d", req.Channel, b)
	}
	return nil
}

// RecordFirmwareArtifact records a caller-signed firmware image and its
// provenance. The registry stores the supplied signature digest; it never
// signs. Re-recording an identical (app, build, sha256) returns the existing
// record; there is no amend path.
func (s *ArtifactServer) RecordFirmwareArtifact(ctx context.Context, req *pb.RecordFirmwareArtifactRequest) (*pb.RecordFirmwareArtifactResponse, error) {
	if err := auth.Require(ctx, auth.RoleFirmwarePublisher); err != nil {
		return nil, err
	}
	if err := validateFirmwareRequest(req); err != nil {
		return nil, err
	}

	var out *pb.RecordFirmwareArtifactResponse
	err := s.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		appID, _, err := s.resolveOwner(ctx, r, repository.ArtifactKindFirmware, strings.Replace(req.Owner, "/", "-", 1))
		if err != nil {
			return err
		}

		existing, err := r.Artifacts().GetFirmwareProvenanceByBuild(ctx, appID, req.BuildNumber)
		switch {
		case err == nil:
			if existing.ImageSHA256 != req.ImageSha256 {
				return status.Errorf(codes.AlreadyExists, "build %d already recorded with a different image_sha256", req.BuildNumber)
			}
			art, gerr := r.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: existing.ArtifactID})
			if gerr != nil {
				return gerr
			}
			out = &pb.RecordFirmwareArtifactResponse{Artifact: artifactToPB(*art), BuildNumber: req.BuildNumber, AlreadyRecorded: true}
			return nil
		case !errors.Is(err, repository.ErrNotFound):
			return err
		}

		// The artifact digest index is unique per (app, major, minor); every b<N>
		// is 0.0, so one image cannot be recorded under two builds of an app.
		switch dup, derr := r.Artifacts().GetFirmwareProvenanceBySHA256(ctx, req.ImageSha256); {
		case derr == nil && dup.AppID == appID:
			return status.Errorf(codes.AlreadyExists, "image_sha256 for build %d is already recorded under build %d", req.BuildNumber, dup.BuildNumber)
		case derr != nil && !errors.Is(derr, repository.ErrNotFound):
			return derr
		}

		build, _, err := r.Builds().RecordBuild(ctx, repository.Build{
			GitSHA:          req.GitCommit,
			WorkflowRunID:   fmt.Sprintf("firmware-%s-%d", appID, req.BuildNumber),
			WorkflowAttempt: 1,
			Actor:           "firmware-publisher",
		})
		if err != nil {
			return err
		}
		version := firmwareVersion(req.BuildNumber)
		if _, err := r.Artifacts().BeginPublish(ctx, repository.ArtifactKindFirmware, appID, version, build.BuildID,
			"s3://"+req.StorageBucket+"/"+req.StorageKey, repository.VersionSourceTag); err != nil {
			return err
		}
		art, _, err := r.Artifacts().RecordArtifact(ctx, repository.Artifact{
			Kind:       repository.ArtifactKindFirmware,
			AppID:      appID,
			Repository: "s3://" + req.StorageBucket + "/" + req.StorageKey,
			Version:    version,
			Digest:     "sha256:" + req.ImageSha256,
			BuildID:    build.BuildID,
		}, nil)
		if err != nil {
			return err
		}
		if err := r.Artifacts().InsertFirmwareProvenance(ctx, repository.FirmwareProvenance{
			ArtifactID:        art.ArtifactID,
			AppID:             appID,
			BuildNumber:       req.BuildNumber,
			GitCommit:         req.GitCommit,
			SignatureDigest:   req.SignatureDigest,
			KeySlotID:         req.KeySlotId,
			Channel:           req.Channel,
			HardwareTarget:    req.HardwareTarget,
			ImageSize:         req.ImageSize,
			TrustAnchorMarker: req.TrustAnchorMarker,
			ImageSHA256:       req.ImageSha256,
			StorageBucket:     req.StorageBucket,
			StorageKey:        req.StorageKey,
		}); err != nil {
			return err
		}
		out = &pb.RecordFirmwareArtifactResponse{Artifact: artifactToPB(*art), BuildNumber: req.BuildNumber}
		return nil
	})
	if err != nil {
		if _, ok := status.FromError(err); ok && status.Code(err) != codes.Unknown {
			return nil, err
		}
		return nil, mapRepoErr(err)
	}
	return out, nil
}
