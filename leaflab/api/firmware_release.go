package main

import (
	"context"
	"crypto/ecdsa"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// firmwarePublisherRole is the OIDC realm role held only by the release CI
// service account. It grants ImportFirmwareRelease and
// WithdrawFirmwareRelease.
const firmwarePublisherRole = "leaflab-firmware-publisher"

// registryFirmware is one build as recorded in App Registry, with the bytes of
// its signed image (envelope header followed by payload).
type registryFirmware struct {
	ArtifactID        string
	BuildNumber       int64
	Channel           string
	GitCommit         string
	HardwareTarget    string
	TrustAnchorMarker string
	ImageSHA256       string // whole signed file
	Image             []byte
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
	InsertFirmwareRelease(ctx context.Context, in FirmwareReleaseInput) (FirmwareReleaseRow, error)
	WithdrawFirmwareRelease(ctx context.Context, releaseID int64, withdrawnBy, reason string) error
}

var _ firmwareReleaseStore = (*Repository)(nil)

// firmwareReleaseDeps is what the release RPCs need. registry and images are
// used only by import, so withdraw works while App Registry is down.
type firmwareReleaseDeps struct {
	store    firmwareReleaseStore
	registry firmwareRegistry
	images   firmwareImageStore
	// prodKeys is indexed by signing key slot.
	prodKeys []*ecdsa.PublicKey
}

// ImportFirmwareRelease is not implemented yet.
func (s *LeafLabAPIServer) ImportFirmwareRelease(context.Context, *pb.ImportFirmwareReleaseRequest) (*pb.ImportFirmwareReleaseResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ImportFirmwareRelease is not implemented")
}

// WithdrawFirmwareRelease is not implemented yet.
func (s *LeafLabAPIServer) WithdrawFirmwareRelease(context.Context, *pb.WithdrawFirmwareReleaseRequest) (*pb.WithdrawFirmwareReleaseResponse, error) {
	return nil, status.Error(codes.Unimplemented, "WithdrawFirmwareRelease is not implemented")
}
