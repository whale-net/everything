package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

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
	if req.Channel != "prod" {
		return status.Errorf(codes.InvalidArgument, "channel %q is not recordable for build %d: only \"prod\" builds enter the registry", req.Channel, b)
	}
	return nil
}

// hasFlashSet reports whether req carries any flash-set field.
func hasFlashSet(req *pb.RecordFirmwareArtifactRequest) bool {
	return len(req.FlashParts) > 0 || req.Chip != "" || req.FlashSize != ""
}

// validateFirmwareFlashSet checks chip, flash_size and the flash part set: the
// set is all-or-nothing and must name every part of
// repository.FirmwareFlashPartNames exactly once.
func validateFirmwareFlashSet(req *pb.RecordFirmwareArtifactRequest) error {
	b := req.BuildNumber
	if req.Chip == "" {
		return status.Errorf(codes.InvalidArgument, "chip is required for a flash set on build %d", b)
	}
	if req.FlashSize == "" {
		return status.Errorf(codes.InvalidArgument, "flash_size is required for a flash set on build %d", b)
	}
	if len(req.FlashParts) == 0 {
		return status.Errorf(codes.InvalidArgument, "flash_parts is required for a flash set on build %d", b)
	}
	known := make(map[string]bool, len(repository.FirmwareFlashPartNames))
	for _, n := range repository.FirmwareFlashPartNames {
		known[n] = true
	}
	seen := make(map[string]bool, len(req.FlashParts))
	for _, p := range req.FlashParts {
		if p == nil {
			return status.Errorf(codes.InvalidArgument, "flash part entry is empty for build %d", b)
		}
		if !known[p.Name] {
			return status.Errorf(codes.InvalidArgument, "unknown flash part %q for build %d", p.Name, b)
		}
		if seen[p.Name] {
			return status.Errorf(codes.InvalidArgument, "duplicate flash part %q for build %d", p.Name, b)
		}
		seen[p.Name] = true
		if p.Offset < 0 {
			return status.Errorf(codes.InvalidArgument, "flash part %q offset must be >= 0 (got %d) for build %d", p.Name, p.Offset, b)
		}
		if p.Size <= 0 {
			return status.Errorf(codes.InvalidArgument, "flash part %q size must be positive (got %d) for build %d", p.Name, p.Size, b)
		}
		if p.Sha256 == "" {
			return status.Errorf(codes.InvalidArgument, "flash part %q sha256 is required for build %d", p.Name, b)
		}
		if p.StorageKey == "" {
			return status.Errorf(codes.InvalidArgument, "flash part %q storage_key is required for build %d", p.Name, b)
		}
	}
	for _, name := range repository.FirmwareFlashPartNames {
		if !seen[name] {
			return status.Errorf(codes.InvalidArgument, "flash set for build %d is missing part %q", b, name)
		}
	}
	return nil
}

// recordFirmwareFlashParts stores the flash-set parts of a new record.
func recordFirmwareFlashParts(ctx context.Context, r repository.Registry, artifactID string, parts []*pb.FirmwareFlashPart) error {
	stored := make([]repository.FirmwareFlashPart, 0, len(parts))
	for _, p := range parts {
		stored = append(stored, repository.FirmwareFlashPart{
			ArtifactID: artifactID,
			Name:       p.Name,
			Offset:     p.Offset,
			Size:       p.Size,
			SHA256:     p.Sha256,
			StorageKey: p.StorageKey,
		})
	}
	return r.Artifacts().InsertFirmwareFlashParts(ctx, artifactID, stored)
}

// flashPartsEqual reports whether stored and requested parts are identical.
func flashPartsEqual(stored []repository.FirmwareFlashPart, requested []*pb.FirmwareFlashPart) bool {
	if len(stored) != len(requested) {
		return false
	}
	byName := make(map[string]repository.FirmwareFlashPart, len(stored))
	for _, p := range stored {
		byName[p.Name] = p
	}
	for _, p := range requested {
		if p == nil {
			return false
		}
		s, ok := byName[p.Name]
		if !ok || s.Offset != p.Offset || s.Size != p.Size || s.SHA256 != p.Sha256 || s.StorageKey != p.StorageKey {
			return false
		}
	}
	return true
}

// firmwareFlashPartsToPB converts stored flash-set parts for the wire.
func firmwareFlashPartsToPB(parts []repository.FirmwareFlashPart) []*pb.FirmwareFlashPart {
	out := make([]*pb.FirmwareFlashPart, 0, len(parts))
	for _, p := range parts {
		out = append(out, &pb.FirmwareFlashPart{
			Name:       p.Name,
			Offset:     p.Offset,
			Size:       p.Size,
			Sha256:     p.SHA256,
			StorageKey: p.StorageKey,
		})
	}
	return out
}

// flashPartsForRecord returns the stored parts of a provenanced record.
func (s *ArtifactServer) flashPartsForRecord(ctx context.Context, artifactID string) ([]repository.FirmwareFlashPart, error) {
	return s.repo.Artifacts().ListFirmwareFlashParts(ctx, artifactID)
}

// reconcileFirmwareBucket pins the recorded bucket to the registry's configured
// RELEASE_TOOLS_S3_BUCKET: an empty request bucket is derived, a differing one
// is rejected. With no bucket configured the request value is used as given.
func (s *ArtifactServer) reconcileFirmwareBucket(req *pb.RecordFirmwareArtifactRequest) error {
	cfg := s.releaseToolsS3Bucket
	if cfg == "" {
		return nil
	}
	if req.StorageBucket == "" {
		req.StorageBucket = cfg
		return nil
	}
	if req.StorageBucket != cfg {
		return status.Errorf(codes.InvalidArgument, "storage_bucket %q for build %d does not match the registry's RELEASE_TOOLS_S3_BUCKET %q", req.StorageBucket, req.BuildNumber, cfg)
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
	if err := s.reconcileFirmwareBucket(req); err != nil {
		return nil, err
	}
	if err := validateFirmwareRequest(req); err != nil {
		return nil, err
	}
	if hasFlashSet(req) {
		if err := validateFirmwareFlashSet(req); err != nil {
			return nil, err
		}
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
				return status.Errorf(codes.AlreadyExists, "build %d already recorded with image_sha256 %s; refusing different image_sha256 %s", req.BuildNumber, existing.ImageSHA256, req.ImageSha256)
			}
			art, gerr := r.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: existing.ArtifactID})
			if gerr != nil {
				return gerr
			}
			if hasFlashSet(req) || existing.Chip != "" || existing.FlashSize != "" {
				stored, lerr := s.flashPartsForRecord(ctx, existing.ArtifactID)
				if lerr != nil {
					return lerr
				}
				if !flashPartsEqual(stored, req.FlashParts) || existing.Chip != req.Chip || existing.FlashSize != req.FlashSize {
					return status.Errorf(codes.AlreadyExists, "build %d is already recorded with a different flash set", req.BuildNumber)
				}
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

		runID := req.WorkflowRunId
		if runID == "" {
			runID = fmt.Sprintf("firmware-%s-%d", appID, req.BuildNumber)
		}
		build, _, err := r.Builds().RecordBuild(ctx, repository.Build{
			GitSHA:          req.GitCommit,
			WorkflowRunID:   runID,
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
			Chip:              req.Chip,
			FlashSize:         req.FlashSize,
		}); err != nil {
			return err
		}
		if hasFlashSet(req) {
			if err := recordFirmwareFlashParts(ctx, r, art.ArtifactID, req.FlashParts); err != nil {
				return err
			}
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

const (
	defaultFirmwarePageSize = 50
	maxFirmwarePageSize     = 200
)

func (s *ArtifactServer) firmwareToPB(ctx context.Context, p repository.FirmwareProvenance) (*pb.FirmwareArtifact, error) {
	r := s.repo
	art, err := r.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: p.ArtifactID})
	if err != nil {
		return nil, err
	}
	app, err := r.Apps().GetAppByID(ctx, p.AppID)
	if err != nil {
		return nil, err
	}
	parts, err := s.flashPartsForRecord(ctx, p.ArtifactID)
	if err != nil {
		return nil, err
	}
	return &pb.FirmwareArtifact{
		Artifact:          artifactToPB(*art),
		Owner:             app.Domain + "/" + app.Name,
		BuildNumber:       p.BuildNumber,
		GitCommit:         p.GitCommit,
		SignatureDigest:   p.SignatureDigest,
		KeySlotId:         p.KeySlotID,
		Channel:           p.Channel,
		HardwareTarget:    p.HardwareTarget,
		ImageSize:         p.ImageSize,
		TrustAnchorMarker: p.TrustAnchorMarker,
		ImageSha256:       p.ImageSHA256,
		StorageBucket:     p.StorageBucket,
		StorageKey:        p.StorageKey,
		Chip:              p.Chip,
		FlashSize:         p.FlashSize,
		FlashParts:        firmwareFlashPartsToPB(parts),
	}, nil
}

func validOwner(owner string) error {
	if d, n, ok := strings.Cut(owner, "/"); !ok || d == "" || n == "" || strings.Contains(n, "/") {
		return status.Errorf(codes.InvalidArgument, "owner %q must be of the form <domain>/<app>", owner)
	}
	return nil
}

// GetFirmwareArtifact returns one firmware record by (owner, build_number) or
// by image_sha256. An unknown key fails NotFound naming it.
func (s *ArtifactServer) GetFirmwareArtifact(ctx context.Context, req *pb.GetFirmwareArtifactRequest) (*pb.GetFirmwareArtifactResponse, error) {
	var (
		rec *repository.FirmwareProvenance
		err error
		key string
	)
	switch k := req.Key.(type) {
	case *pb.GetFirmwareArtifactRequest_Build:
		if k.Build == nil {
			return nil, status.Error(codes.InvalidArgument, "build key is empty")
		}
		if err := validOwner(k.Build.Owner); err != nil {
			return nil, err
		}
		key = fmt.Sprintf("build %d of %s", k.Build.BuildNumber, k.Build.Owner)
		app, aerr := s.repo.Apps().GetAppByFullName(ctx, strings.Replace(k.Build.Owner, "/", "-", 1))
		if aerr != nil {
			return nil, status.Errorf(codes.NotFound, "firmware %s: app not found", key)
		}
		rec, err = s.repo.Artifacts().GetFirmwareProvenanceByBuild(ctx, app.AppID, k.Build.BuildNumber)
	case *pb.GetFirmwareArtifactRequest_ImageSha256:
		if k.ImageSha256 == "" {
			return nil, status.Error(codes.InvalidArgument, "image_sha256 is empty")
		}
		key = "image_sha256 " + k.ImageSha256
		rec, err = s.repo.Artifacts().GetFirmwareProvenanceBySHA256(ctx, k.ImageSha256)
	default:
		return nil, status.Error(codes.InvalidArgument, "one of build or image_sha256 is required")
	}
	if errors.Is(err, repository.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "firmware %s not found", key)
	}
	if err != nil {
		return nil, mapRepoErr(err)
	}
	fw, err := s.firmwareToPB(ctx, *rec)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	return &pb.GetFirmwareArtifactResponse{Firmware: fw}, nil
}

// ListFirmwareArtifacts returns every recorded build of an app numbered above the
// cursor, ascending by build number. page_token is the last build returned.
func (s *ArtifactServer) ListFirmwareArtifacts(ctx context.Context, req *pb.ListFirmwareArtifactsRequest) (*pb.ListFirmwareArtifactsResponse, error) {
	if err := validOwner(req.Owner); err != nil {
		return nil, err
	}
	cursor := req.AfterBuildNumber
	if cursor < 0 {
		return nil, status.Errorf(codes.InvalidArgument, "after_build_number must be >= 0 (got %d)", cursor)
	}
	if req.PageToken != "" {
		n, err := strconv.ParseInt(req.PageToken, 10, 64)
		if err != nil || n < 0 {
			return nil, status.Errorf(codes.InvalidArgument, "invalid page_token %q", req.PageToken)
		}
		if n > cursor {
			cursor = n
		}
	}
	size := int(req.PageSize)
	if size <= 0 {
		size = defaultFirmwarePageSize
	}
	if size > maxFirmwarePageSize {
		size = maxFirmwarePageSize
	}
	app, err := s.repo.Apps().GetAppByFullName(ctx, strings.Replace(req.Owner, "/", "-", 1))
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "app %q not found", req.Owner)
	}
	recs, err := s.repo.Artifacts().ListFirmwareProvenanceAfterBuild(ctx, app.AppID, cursor, size+1)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	resp := &pb.ListFirmwareArtifactsResponse{}
	if len(recs) > size {
		recs = recs[:size]
		resp.NextPageToken = strconv.FormatInt(recs[size-1].BuildNumber, 10)
	}
	for _, p := range recs {
		fw, err := s.firmwareToPB(ctx, p)
		if err != nil {
			return nil, mapRepoErr(err)
		}
		resp.Firmware = append(resp.Firmware, fw)
	}
	return resp, nil
}

// downloadFirmwareTTL bounds how long a DownloadFirmware URL stays valid.
const downloadFirmwareTTL = 15 * time.Minute

// DownloadFirmware returns a presigned GET for a firmware artifact's stored
// object, signed against the configured bucket only.
func (s *ArtifactServer) DownloadFirmware(ctx context.Context, req *pb.DownloadFirmwareRequest) (*pb.DownloadFirmwareResponse, error) {
	if req.ArtifactId == "" {
		return nil, status.Error(codes.InvalidArgument, "artifact_id is required")
	}
	art, err := s.repo.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: req.ArtifactId})
	if errors.Is(err, repository.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "artifact %q not found", req.ArtifactId)
	}
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if art.Kind != repository.ArtifactKindFirmware {
		return nil, status.Errorf(codes.InvalidArgument, "artifact %q is not a firmware artifact", req.ArtifactId)
	}
	if art.State == repository.ArtifactStateArchived {
		return nil, archivedArtifactError(art.ArtifactID)
	}
	rec, err := s.repo.Artifacts().GetFirmwareProvenanceByArtifactID(ctx, art.ArtifactID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "firmware record for artifact %q not found", req.ArtifactId)
	}
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if name := req.GetPartName(); name != "" {
		return s.presignFirmwareFlashPart(ctx, rec, name)
	}
	return s.presignFirmware(ctx, rec)
}

// presignFirmwareFlashPart presigns one named part of a record's flash set.
func (s *ArtifactServer) presignFirmwareFlashPart(ctx context.Context, rec *repository.FirmwareProvenance, name string) (*pb.DownloadFirmwareResponse, error) {
	if s.releaseToolsS3Bucket == "" || rec.StorageBucket != s.releaseToolsS3Bucket {
		return nil, status.Errorf(codes.FailedPrecondition, "firmware object bucket %q is not the registry's configured release-tools bucket", rec.StorageBucket)
	}
	part, err := s.repo.Artifacts().GetFirmwareFlashPart(ctx, rec.ArtifactID, name)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "flash part %q not found for firmware artifact %q", name, rec.ArtifactID)
	}
	if err != nil {
		return nil, mapRepoErr(err)
	}
	url, err := s.presignReleaseToolsKey(ctx, part.StorageKey, downloadFirmwareTTL)
	if err != nil {
		return nil, err
	}
	return &pb.DownloadFirmwareResponse{
		Url:       url,
		Sha256:    part.SHA256,
		SizeBytes: part.Size,
		ExpiresAt: time.Now().Add(downloadFirmwareTTL).Unix(),
	}, nil
}

// presignFirmware presigns a firmware record's stored object, signed against
// the configured bucket only; a bucket mismatch is FailedPrecondition.
func (s *ArtifactServer) presignFirmware(ctx context.Context, rec *repository.FirmwareProvenance) (*pb.DownloadFirmwareResponse, error) {
	if s.releaseToolsS3Bucket == "" || rec.StorageBucket != s.releaseToolsS3Bucket {
		return nil, status.Errorf(codes.FailedPrecondition, "firmware object bucket %q is not the registry's configured release-tools bucket", rec.StorageBucket)
	}
	url, err := s.presignReleaseToolsKey(ctx, rec.StorageKey, downloadFirmwareTTL)
	if err != nil {
		return nil, err
	}
	return &pb.DownloadFirmwareResponse{
		Url:       url,
		Sha256:    rec.ImageSHA256,
		SizeBytes: rec.ImageSize,
		ExpiresAt: time.Now().Add(downloadFirmwareTTL).Unix(),
	}, nil
}

// ResolvePromotedFirmware resolves the firmware build currently promoted to an
// environment, with a presigned download. Anonymous; never falls back to
// another environment.
func (s *ArtifactServer) ResolvePromotedFirmware(ctx context.Context, req *pb.ResolvePromotedFirmwareRequest) (*pb.ResolvePromotedFirmwareResponse, error) {
	if req.Environment == "" {
		return nil, status.Error(codes.InvalidArgument, "environment is required")
	}
	if req.Domain == "" || req.Name == "" || strings.Contains(req.Name, "/") {
		return nil, status.Errorf(codes.InvalidArgument, "domain and name are required (got %q/%q)", req.Domain, req.Name)
	}
	owner := req.Domain + "/" + req.Name
	notPromoted := status.Errorf(codes.NotFound, "firmware %q has no build promoted to environment %q", owner, req.Environment)
	env, err := s.repo.Environments().Get(ctx, req.Environment)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, notPromoted
		}
		return nil, mapRepoErr(err)
	}
	promo, err := s.repo.Promotions().GetCurrent(ctx, env.EnvironmentID, repository.FirmwareTargetKey(req.Domain, req.Name))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, notPromoted
		}
		return nil, mapRepoErr(err)
	}
	if promo.ArtifactID != "" {
		art, aerr := s.repo.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: promo.ArtifactID})
		if aerr == nil && art.State == repository.ArtifactStateArchived {
			return nil, archivedArtifactError(art.ArtifactID)
		}
		if aerr != nil && !errors.Is(aerr, repository.ErrNotFound) {
			return nil, mapRepoErr(aerr)
		}
	}
	rec, err := s.repo.Artifacts().GetFirmwareProvenanceByArtifactID(ctx, promo.ArtifactID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, notPromoted
		}
		return nil, mapRepoErr(err)
	}
	dl, err := s.presignFirmware(ctx, rec)
	if err != nil {
		return nil, err
	}
	return &pb.ResolvePromotedFirmwareResponse{
		BuildNumber: rec.BuildNumber,
		Version:     promo.Version,
		Sha256:      dl.Sha256,
		SizeBytes:   dl.SizeBytes,
		Url:         dl.Url,
		ExpiresAt:   dl.ExpiresAt,
	}, nil
}
