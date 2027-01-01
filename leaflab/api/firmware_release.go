package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/whale-net/everything/libs/go/grpcauth"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// firmwarePublisherRole is the OIDC realm role held only by the release CI
// service account. It grants ImportFirmwareRelease and
// WithdrawFirmwareRelease.
const firmwarePublisherRole = "leaflab-firmware-publisher"

// registryFirmwarePart is one downloaded part of a release's USB flash set.
type registryFirmwarePart struct {
	Name   string
	Offset int64
	Size   int64
	SHA256 string
	Data   []byte
}

// registryFirmware is one build as recorded in App Registry, with the bytes of
// its signed image (envelope header followed by payload) and, when recorded,
// its USB flash-set parts.
type registryFirmware struct {
	ArtifactID        string
	BuildNumber       int64
	Channel           string
	GitCommit         string
	HardwareTarget    string
	TrustAnchorMarker string
	ImageSHA256       string // whole signed file
	Image             []byte
	Chip              string
	FlashSize         string
	Parts             []registryFirmwarePart
}

// firmwareRegistry reads a production build from App Registry. Errors must not
// carry the download URL.
type firmwareRegistry interface {
	FetchFirmware(ctx context.Context, buildNumber int64) (registryFirmware, error)
}

// firmwareImageStore copies a verified signed image into LeafLab's own bucket.
type firmwareImageStore interface {
	PutReleaseImage(ctx context.Context, key string, image []byte) error
}

// firmwareReleaseStore is the release subset of *Repository.
type firmwareReleaseStore interface {
	GetFirmwareReleaseByBuild(ctx context.Context, buildNumber int64) (FirmwareReleaseRow, bool, error)
	MaxFirmwareBuildNumber(ctx context.Context) (int64, error)
	InsertFirmwareRelease(ctx context.Context, in FirmwareReleaseInput) (FirmwareReleaseRow, error)
	GetFirmwareFlashSet(ctx context.Context, releaseID int64) ([]FirmwareFlashPartRow, error)
	WithdrawFirmwareRelease(ctx context.Context, releaseID int64, withdrawnBy, reason string) error
}

var _ firmwareReleaseStore = (*Repository)(nil)

// firmwareReleaseDeps is what the release RPCs need. registry and images are
// used only by import, so withdraw works while App Registry is down; either is
// nil when unconfigured.
type firmwareReleaseDeps struct {
	store    firmwareReleaseStore
	registry firmwareRegistry
	images   firmwareImageStore
	// prodKeys is indexed by signing key slot.
	prodKeys []*ecdsa.PublicKey
}

// WithFirmwareReleases enables the release RPCs.
func (s *LeafLabAPIServer) WithFirmwareReleases(d *firmwareReleaseDeps) *LeafLabAPIServer {
	s.releases = d
	return s
}

// releaseObjectKey is where LeafLab keeps its copy of a release.
func releaseObjectKey(buildNumber int64, imageSHA256 string) string {
	return fmt.Sprintf("leaflab/firmware/releases/%d-%s.ota", buildNumber, imageSHA256)
}

// releasePartObjectKey is where LeafLab keeps one part of a release's USB
// flash set.
func releasePartObjectKey(buildNumber int64, partName, partSHA256 string) string {
	return fmt.Sprintf("leaflab/firmware/releases/%d-parts/%s-%s.bin", buildNumber, partName, partSHA256)
}

// releasePublisher returns the caller's identity when it is the release CI
// service account.
func releasePublisher(ctx context.Context) (string, bool) {
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok || !claims.IsServiceAccount || !slices.Contains(claims.Roles, firmwarePublisherRole) {
		return "", false
	}
	if claims.ClientID != "" {
		return claims.ClientID, true
	}
	return claims.Subject, true
}

// ImportFirmwareRelease copies one App Registry build into LeafLab after
// verifying it. A refusal stores nothing.
func (s *LeafLabAPIServer) ImportFirmwareRelease(ctx context.Context, req *pb.ImportFirmwareReleaseRequest) (*pb.ImportFirmwareReleaseResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	caller, ok := releasePublisher(ctx)
	if !ok {
		return nil, status.Error(codes.PermissionDenied, "only the release CI identity may import firmware")
	}
	build := req.GetBuildNumber()
	if build <= 0 {
		return nil, status.Error(codes.InvalidArgument, "build_number must be positive")
	}
	deps := s.releases
	if deps == nil {
		return nil, status.Error(codes.FailedPrecondition, "firmware releases are not configured")
	}

	if resp, err := s.importedRelease(ctx, build); resp != nil || err != nil {
		return resp, err
	}
	if deps.registry == nil {
		return nil, status.Error(codes.FailedPrecondition, "App Registry is not configured (APP_REGISTRY_ADDRESS); see leaflab/api/ENV.md")
	}
	if deps.images == nil {
		return nil, status.Error(codes.FailedPrecondition, "firmware storage is not configured (FIRMWARE_S3_BUCKET); see leaflab/api/ENV.md")
	}
	newest, err := deps.store.MaxFirmwareBuildNumber(ctx)
	if err != nil {
		s.logger.Error("read newest firmware build failed", "build_number", build, "error", err)
		return nil, status.Error(codes.Internal, "import firmware release failed")
	}
	if build <= newest {
		return s.refuseNotNewer(ctx, build)
	}

	fw, err := deps.registry.FetchFirmware(ctx, build)
	if err != nil {
		s.logger.Error("fetch firmware from App Registry failed", "build_number", build, "error", err)
		return nil, err
	}
	input, err := verifyRegistryFirmware(fw, build, deps.prodKeys)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "build %d refused: %v", build, err)
	}
	if err := deps.images.PutReleaseImage(ctx, input.ObjectKey, fw.Image); err != nil {
		s.logger.Error("store firmware image failed", "build_number", build, "error", err)
		return nil, status.Error(codes.Unavailable, "storing the firmware image failed")
	}
	for _, part := range fw.Parts {
		key := releasePartObjectKey(build, part.Name, part.SHA256)
		if err := deps.images.PutReleaseImage(ctx, key, part.Data); err != nil {
			s.logger.Error("store firmware flash part failed", "build_number", build, "part", part.Name, "error", err)
			return nil, status.Error(codes.Unavailable, "storing the firmware flash set failed")
		}
	}
	row, err := deps.store.InsertFirmwareRelease(ctx, input)
	if errors.Is(err, ErrFirmwareReleaseNotNewer) {
		return s.refuseNotNewer(ctx, build)
	}
	if err != nil {
		s.logger.Error("record firmware release failed", "build_number", build, "error", err)
		return nil, status.Error(codes.Internal, "record firmware release failed")
	}
	s.logger.Info("firmware release imported", "release_id", row.ReleaseID, "build_number", row.BuildNumber,
		"hardware_target", row.HardwareTarget, "imported_by", caller)
	return &pb.ImportFirmwareReleaseResponse{Release: firmwareReleasePB(row)}, nil
}

// importedRelease returns the response for an already-imported build, or nil.
func (s *LeafLabAPIServer) importedRelease(ctx context.Context, build int64) (*pb.ImportFirmwareReleaseResponse, error) {
	row, found, err := s.releases.store.GetFirmwareReleaseByBuild(ctx, build)
	if err != nil {
		s.logger.Error("look up firmware release failed", "build_number", build, "error", err)
		return nil, status.Error(codes.Internal, "import firmware release failed")
	}
	if !found {
		return nil, nil
	}
	return &pb.ImportFirmwareReleaseResponse{Release: firmwareReleasePB(row), AlreadyImported: true}, nil
}

// refuseNotNewer refuses a build, unless a concurrent import just recorded it.
func (s *LeafLabAPIServer) refuseNotNewer(ctx context.Context, build int64) (*pb.ImportFirmwareReleaseResponse, error) {
	if resp, err := s.importedRelease(ctx, build); resp != nil || err != nil {
		return resp, err
	}
	return nil, status.Errorf(codes.FailedPrecondition, "build %d refused: it is not newer than every earlier release", build)
}

// verifyRegistryFirmware checks the signed image against the registry's record
// and returns what to record.
func verifyRegistryFirmware(fw registryFirmware, build int64, keys []*ecdsa.PublicKey) (FirmwareReleaseInput, error) {
	image, err := verifyProdImage(fw.Image, keys)
	if err != nil {
		return FirmwareReleaseInput{}, err
	}
	sum := sha256.Sum256(fw.Image)
	imageSHA := hex.EncodeToString(sum[:])
	switch {
	case fw.Channel != "prod":
		err = errors.New("App Registry does not record it on the prod channel")
	case image.BuildNumber != build || fw.BuildNumber != build:
		err = fmt.Errorf("build numbers disagree (signed header %d, App Registry %d)", image.BuildNumber, fw.BuildNumber)
	case image.HardwareTarget == "" || image.HardwareTarget != fw.HardwareTarget:
		err = fmt.Errorf("hardware targets disagree (signed header %q, App Registry %q)", image.HardwareTarget, fw.HardwareTarget)
	case fw.TrustAnchorMarker == "":
		err = errors.New("App Registry records no trust-anchor marker")
	case !strings.EqualFold(imageSHA, fw.ImageSHA256):
		err = errors.New("downloaded image does not match App Registry's SHA-256")
	case fw.ArtifactID == "":
		err = errors.New("App Registry returned no artifact id")
	}
	if err != nil {
		return FirmwareReleaseInput{}, err
	}
	parts, err := verifyRegistryFlashSet(fw, build, hex.EncodeToString(image.PayloadSHA256[:]))
	if err != nil {
		return FirmwareReleaseInput{}, err
	}
	return FirmwareReleaseInput{
		BuildNumber:        build,
		HardwareTarget:     image.HardwareTarget,
		TrustAnchorMarker:  fw.TrustAnchorMarker,
		SigningKeySlot:     image.KeySlot,
		ImageSHA256:        imageSHA,
		PayloadSizeBytes:   int64(len(image.Payload)),
		PayloadSHA256:      hex.EncodeToString(image.PayloadSHA256[:]),
		GitCommit:          fw.GitCommit,
		ObjectKey:          releaseObjectKey(build, imageSHA),
		RegistryArtifactID: fw.ArtifactID,
		Chip:               fw.Chip,
		FlashSize:          fw.FlashSize,
		FlashParts:         parts,
	}, nil
}

// flashSetPartNames is the complete set of parts a USB flash set carries.
var flashSetPartNames = []string{"bootloader", "partitions", "otadata", "app"}

// verifyRegistryFlashSet checks a release's downloaded USB flash set against
// its recorded digests. A record with no flash-set fields stays OTA-only.
func verifyRegistryFlashSet(fw registryFirmware, build int64, payloadSHA256 string) ([]FirmwareFlashPartRow, error) {
	if fw.Chip == "" && fw.FlashSize == "" && len(fw.Parts) == 0 {
		return nil, nil
	}
	if fw.Chip == "" {
		return nil, errors.New("flash set has no chip")
	}
	if fw.FlashSize == "" {
		return nil, errors.New("flash set has no flash size")
	}
	byName := make(map[string]registryFirmwarePart, len(fw.Parts))
	for _, part := range fw.Parts {
		if !slices.Contains(flashSetPartNames, part.Name) {
			return nil, fmt.Errorf("flash set has unknown part %q", part.Name)
		}
		if _, dup := byName[part.Name]; dup {
			return nil, fmt.Errorf("flash set has duplicate part %q", part.Name)
		}
		if part.Offset < 0 {
			return nil, fmt.Errorf("flash part %q has a negative offset", part.Name)
		}
		if part.Size <= 0 {
			return nil, fmt.Errorf("flash part %q has no data", part.Name)
		}
		if int64(len(part.Data)) != part.Size {
			return nil, fmt.Errorf("flash part %q is %d bytes, recorded size is %d", part.Name, len(part.Data), part.Size)
		}
		sum := sha256.Sum256(part.Data)
		if got := hex.EncodeToString(sum[:]); got != part.SHA256 {
			return nil, fmt.Errorf("flash part %q does not match its recorded SHA-256", part.Name)
		}
		if part.Name == "app" && part.SHA256 != payloadSHA256 {
			return nil, errors.New("flash app part does not match the signed payload SHA-256")
		}
		byName[part.Name] = part
	}
	parts := make([]FirmwareFlashPartRow, 0, len(flashSetPartNames))
	for _, name := range flashSetPartNames {
		part, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("flash set is missing part %q", name)
		}
		parts = append(parts, FirmwareFlashPartRow{
			Name:      name,
			Offset:    part.Offset,
			Size:      part.Size,
			SHA256:    part.SHA256,
			ObjectKey: releasePartObjectKey(build, name, part.SHA256),
		})
	}
	return parts, nil
}

// WithdrawFirmwareRelease is allowed to the release CI identity and LeafLab
// admins. It needs neither App Registry nor object storage.
func (s *LeafLabAPIServer) WithdrawFirmwareRelease(ctx context.Context, req *pb.WithdrawFirmwareReleaseRequest) (*pb.WithdrawFirmwareReleaseResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	by, ok := releasePublisher(ctx)
	if !ok {
		userID, err := s.requireAdmin(ctx)
		if err != nil {
			return nil, err
		}
		by = fmt.Sprintf("leaflab_user:%d", userID)
	}
	reason := strings.TrimSpace(req.GetReason())
	if req.GetReleaseId() <= 0 || reason == "" {
		return nil, status.Error(codes.InvalidArgument, "release_id and reason are required")
	}
	if s.releases == nil {
		return nil, status.Error(codes.FailedPrecondition, "firmware releases are not configured")
	}
	err := s.releases.store.WithdrawFirmwareRelease(ctx, req.GetReleaseId(), by, reason)
	if errors.Is(err, ErrFirmwareReleaseNotFound) {
		return nil, status.Errorf(codes.NotFound, "release %d not found", req.GetReleaseId())
	}
	if err != nil {
		s.logger.Error("withdraw firmware release failed", "release_id", req.GetReleaseId(), "error", err)
		return nil, status.Error(codes.Internal, "withdraw firmware release failed")
	}
	s.logger.Info("firmware release withdrawn", "release_id", req.GetReleaseId(), "withdrawn_by", by)
	return &pb.WithdrawFirmwareReleaseResponse{}, nil
}

func firmwareReleasePB(row FirmwareReleaseRow) *pb.FirmwareRelease {
	out := &pb.FirmwareRelease{
		ReleaseId:         row.ReleaseID,
		BuildNumber:       row.BuildNumber,
		HardwareTarget:    row.HardwareTarget,
		TrustAnchorMarker: row.TrustAnchorMarker,
		SigningKeySlot:    row.SigningKeySlot,
		GitCommit:         row.GitCommit,
		PayloadSizeBytes:  row.PayloadSizeBytes,
		PayloadSha256:     row.PayloadSHA256,
		PublishedAt:       timestamppb.New(row.PublishedAt),
	}
	if row.WithdrawnAt != nil {
		out.WithdrawnAt = timestamppb.New(*row.WithdrawnAt)
	}
	return out
}
