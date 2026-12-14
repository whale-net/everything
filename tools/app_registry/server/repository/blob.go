package repository

import (
	"fmt"
	"regexp"
	"time"
)

var blobDigestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Blob is a content-addressed object, identified by the SHA-256 of its exact
// stored bytes. It is unrelated to artifact.digest.
type Blob struct {
	Digest    string
	SizeBytes int64
	MediaKind string
	CreatedAt time.Time
}

// VersionBlobRef links an artifact version to a blob under a free-form role
// (a platform or file name such as "checksums.txt").
type VersionBlobRef struct {
	ArtifactID string
	Role       string
	BlobDigest string
}

// ParseDigest accepts only "sha256:<64 lowercase hex>" and returns it unchanged.
func ParseDigest(s string) (string, error) {
	if !blobDigestRE.MatchString(s) {
		return "", fmt.Errorf("%w: blob digest must be sha256:<64 lowercase hex>", ErrInvalidArgument)
	}
	return s, nil
}

// CASKey is the object key for a blob, derived solely from its digest.
func CASKey(digest string) (string, error) {
	d, err := ParseDigest(digest)
	if err != nil {
		return "", err
	}
	return "blobs/sha256/" + d[len("sha256:"):], nil
}
