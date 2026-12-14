package repository

import "time"

// FirmwareProvenance is the immutable provenance record of one signed firmware
// artifact. ImageSHA256 is the image's own hash, independent of artifact.digest
// and the CAS blob key. TrustAnchorMarker is opaque; nil means absent.
type FirmwareProvenance struct {
	ArtifactID        string
	AppID             string
	BuildNumber       int64
	GitCommit         string
	SignatureDigest   string
	KeySlotID         string
	Channel           string
	HardwareTarget    string
	ImageSize         int64
	TrustAnchorMarker *string
	ImageSHA256       string
	StorageBucket     string
	StorageKey        string
	CreatedAt         time.Time
}
