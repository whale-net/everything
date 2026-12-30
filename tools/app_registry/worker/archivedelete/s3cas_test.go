package archivedelete

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

const scopeS3CASDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const scopeS3CASKey = "blobs/sha256/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// scopeArchiveRefCounter simulates both reference sources checked by FR-8:
// artifact_version_blob.blob_digest and firmware_provenance.storage_key.
type scopeArchiveRefCounter struct {
	versionBlobs   map[string]map[string]bool // digest -> artifact ids
	provenanceKeys map[string]map[string]bool // storage key -> artifact ids
	err            error

	calls          int
	lastDigest     string
	lastStorageKey string
	lastExclude    string
}

func newScopeArchiveRefCounter() *scopeArchiveRefCounter {
	return &scopeArchiveRefCounter{
		versionBlobs:   map[string]map[string]bool{},
		provenanceKeys: map[string]map[string]bool{},
	}
}

func (c *scopeArchiveRefCounter) addVersionBlobRef(digest, artifactID string) {
	if c.versionBlobs[digest] == nil {
		c.versionBlobs[digest] = map[string]bool{}
	}
	c.versionBlobs[digest][artifactID] = true
}

func (c *scopeArchiveRefCounter) addProvenanceStorageKeyRef(key, artifactID string) {
	if c.provenanceKeys[key] == nil {
		c.provenanceKeys[key] = map[string]bool{}
	}
	c.provenanceKeys[key][artifactID] = true
}

func (c *scopeArchiveRefCounter) CountOtherBlobReferences(ctx context.Context, digest, storageKey, excludeArtifactID string) (int, error) {
	c.calls++
	c.lastDigest = digest
	c.lastStorageKey = storageKey
	c.lastExclude = excludeArtifactID
	if c.err != nil {
		return 0, c.err
	}
	other := map[string]bool{}
	if digest != "" {
		for id := range c.versionBlobs[digest] {
			if id != excludeArtifactID {
				other[id] = true
			}
		}
	}
	if storageKey != "" {
		for id := range c.provenanceKeys[storageKey] {
			if id != excludeArtifactID {
				other[id] = true
			}
		}
	}
	return len(other), nil
}

type scopeRecordingDeleter struct {
	deleted []string
	err     error
}

func (d *scopeRecordingDeleter) Delete(ctx context.Context, key string) error {
	d.deleted = append(d.deleted, key)
	return d.err
}

func TestS3CASAdapterDeleteSuccess(t *testing.T) {
	refs := newScopeArchiveRefCounter()
	objects := &scopeRecordingDeleter{}
	adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
	if err != nil {
		t.Fatalf("NewS3CASAdapter: %v", err)
	}
	res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
		ArtifactID:      "artifact-1",
		StorageBackend:  repository.StorageBackendS3,
		TargetReference: scopeS3CASDigest,
	})
	if err != nil {
		t.Fatalf("Delete returned error: %v", err)
	}
	if res.Status != OutcomeDeleted {
		t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
	}
	if len(objects.deleted) != 1 || objects.deleted[0] != scopeS3CASKey {
		t.Fatalf("deleted keys = %v, want [%s]", objects.deleted, scopeS3CASKey)
	}
	if refs.lastDigest != scopeS3CASDigest {
		t.Fatalf("counter digest = %q, want %q", refs.lastDigest, scopeS3CASDigest)
	}
	if refs.lastStorageKey != scopeS3CASKey {
		t.Fatalf("counter storage key = %q, want %q", refs.lastStorageKey, scopeS3CASKey)
	}
	if refs.lastExclude != "artifact-1" {
		t.Fatalf("counter excluded artifact = %q", refs.lastExclude)
	}
}

func TestS3CASAdapterSharedBlobProtection(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*scopeArchiveRefCounter)
	}{
		{
			name: "referenced by artifact_version_blob",
			setup: func(c *scopeArchiveRefCounter) {
				c.addVersionBlobRef(scopeS3CASDigest, "other-artifact")
			},
		},
		{
			name: "referenced by firmware_provenance storage_key",
			setup: func(c *scopeArchiveRefCounter) {
				c.addProvenanceStorageKeyRef(scopeS3CASKey, "firmware-artifact")
			},
		},
		{
			name: "referenced by both tables",
			setup: func(c *scopeArchiveRefCounter) {
				c.addVersionBlobRef(scopeS3CASDigest, "other-artifact")
				c.addProvenanceStorageKeyRef(scopeS3CASKey, "firmware-artifact")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			refs := newScopeArchiveRefCounter()
			tc.setup(refs)
			objects := &scopeRecordingDeleter{}
			adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
			if err != nil {
				t.Fatalf("NewS3CASAdapter: %v", err)
			}
			res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
				ArtifactID:      "artifact-1",
				StorageBackend:  repository.StorageBackendS3,
				TargetReference: scopeS3CASDigest,
			})
			if err != nil {
				t.Fatalf("Delete returned error: %v", err)
			}
			if res.Status != OutcomeSkipped {
				t.Fatalf("status = %q, want %q", res.Status, OutcomeSkipped)
			}
			if res.SkipReason == "" {
				t.Fatal("expected skip reason for shared blob")
			}
			if len(objects.deleted) != 0 {
				t.Fatalf("shared blob was deleted: %v", objects.deleted)
			}
		})
	}
}

func TestS3CASAdapterSelfReferenceDoesNotBlockDelete(t *testing.T) {
	refs := newScopeArchiveRefCounter()
	refs.addVersionBlobRef(scopeS3CASDigest, "artifact-1")
	refs.addProvenanceStorageKeyRef(scopeS3CASKey, "artifact-1")
	objects := &scopeRecordingDeleter{}
	adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
	if err != nil {
		t.Fatalf("NewS3CASAdapter: %v", err)
	}
	res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
		ArtifactID:      "artifact-1",
		StorageBackend:  repository.StorageBackendS3,
		TargetReference: scopeS3CASDigest,
	})
	if err != nil {
		t.Fatalf("Delete returned error: %v", err)
	}
	if res.Status != OutcomeDeleted {
		t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
	}
	if len(objects.deleted) != 1 {
		t.Fatalf("deleted keys = %v, want 1 delete", objects.deleted)
	}
}

func TestS3CASAdapterNoSuchKeyIsIdempotentSuccess(t *testing.T) {
	refs := newScopeArchiveRefCounter()
	objects := &scopeRecordingDeleter{
		err: errors.New("operation error S3: DeleteObject, https response error StatusCode: 404, NoSuchKey"),
	}
	adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
	if err != nil {
		t.Fatalf("NewS3CASAdapter: %v", err)
	}
	res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
		ArtifactID:      "artifact-1",
		TargetReference: scopeS3CASDigest,
	})
	if err != nil {
		t.Fatalf("Delete returned error: %v", err)
	}
	if res.Status != OutcomeDeleted {
		t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
	}
}

func TestS3CASAdapterErrorClassification(t *testing.T) {
	t.Run("refcount failure is transient", func(t *testing.T) {
		refs := newScopeArchiveRefCounter()
		refs.err = errors.New("database unreachable")
		objects := &scopeRecordingDeleter{}
		adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
		if err != nil {
			t.Fatalf("NewS3CASAdapter: %v", err)
		}
		_, err = adapter.Delete(context.Background(), repository.ArchiveCandidate{
			ArtifactID:      "artifact-1",
			TargetReference: scopeS3CASDigest,
		})
		if !IsTransient(err) {
			t.Fatalf("expected transient error, got %v", err)
		}
		if len(objects.deleted) != 0 {
			t.Fatalf("deleted keys = %v, want none", objects.deleted)
		}
	})

	t.Run("transient delete failures", func(t *testing.T) {
		for _, msg := range []string{
			"operation error S3: DeleteObject, StatusCode: 503, ServiceUnavailable",
			"operation error S3: DeleteObject, StatusCode: 429, SlowDown",
			"i/o timeout",
		} {
			refs := newScopeArchiveRefCounter()
			objects := &scopeRecordingDeleter{err: errors.New(msg)}
			adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
			if err != nil {
				t.Fatalf("NewS3CASAdapter: %v", err)
			}
			_, err = adapter.Delete(context.Background(), repository.ArchiveCandidate{
				ArtifactID:      "artifact-1",
				TargetReference: scopeS3CASDigest,
			})
			if !IsTransient(err) {
				t.Fatalf("%s: expected transient error, got %v", msg, err)
			}
		}
	})

	t.Run("permanent delete failure", func(t *testing.T) {
		refs := newScopeArchiveRefCounter()
		objects := &scopeRecordingDeleter{err: errors.New("AccessDenied: access denied")}
		adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
		if err != nil {
			t.Fatalf("NewS3CASAdapter: %v", err)
		}
		_, err = adapter.Delete(context.Background(), repository.ArchiveCandidate{
			ArtifactID:      "artifact-1",
			TargetReference: scopeS3CASDigest,
		})
		if !IsPermanent(err) {
			t.Fatalf("expected permanent error, got %v", err)
		}
	})

	t.Run("invalid target reference is permanent", func(t *testing.T) {
		refs := newScopeArchiveRefCounter()
		objects := &scopeRecordingDeleter{}
		adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
		if err != nil {
			t.Fatalf("NewS3CASAdapter: %v", err)
		}
		_, err = adapter.Delete(context.Background(), repository.ArchiveCandidate{
			ArtifactID:      "artifact-1",
			TargetReference: "sha256:not-a-digest",
		})
		if !IsPermanent(err) {
			t.Fatalf("expected permanent error, got %v", err)
		}
	})
}

func TestNewS3CASAdapterValidation(t *testing.T) {
	refs := newScopeArchiveRefCounter()
	objects := &scopeRecordingDeleter{}
	if _, err := NewS3CASAdapter(S3CASConfig{}, refs, objects); err == nil {
		t.Fatal("expected error for missing bucket")
	}
	if _, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, nil, objects); err == nil {
		t.Fatal("expected error for missing ref counter")
	}
	if _, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, nil); err == nil {
		t.Fatal("expected error for missing object deleter")
	}
	adapter, err := NewS3CASAdapter(S3CASConfig{Bucket: "cas"}, refs, objects)
	if err != nil {
		t.Fatalf("NewS3CASAdapter: %v", err)
	}
	if adapter.Backend() != repository.StorageBackendS3 {
		t.Fatalf("backend = %q", adapter.Backend())
	}
}

func TestResolveCASReference(t *testing.T) {
	tests := []struct {
		ref             string
		wantDigest      string
		wantStorageKey  string
		wantErr         bool
	}{
		{ref: scopeS3CASDigest, wantDigest: scopeS3CASDigest, wantStorageKey: scopeS3CASKey},
		{ref: scopeS3CASKey, wantDigest: scopeS3CASDigest, wantStorageKey: scopeS3CASKey},
		{ref: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", wantDigest: scopeS3CASDigest, wantStorageKey: scopeS3CASKey},
		{ref: "s3://cas/" + scopeS3CASKey, wantDigest: scopeS3CASDigest, wantStorageKey: scopeS3CASKey},
		{ref: "firmware/opaque-key.bin", wantDigest: "", wantStorageKey: "firmware/opaque-key.bin"},
		{ref: "", wantErr: true},
		{ref: "sha256:not-a-digest", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.ref, func(t *testing.T) {
			digest, key, err := resolveCASReference(tc.ref)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q/%q", digest, key)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if digest != tc.wantDigest || key != tc.wantStorageKey {
				t.Fatalf("got %q/%q, want %q/%q", digest, key, tc.wantDigest, tc.wantStorageKey)
			}
		})
	}
}

func TestClassifyHTTPFailureBoundsBody(t *testing.T) {
	err := classifyHTTPFailure("op", 500, strings.Repeat("x", maxErrorBodyBytes*2))
	if !IsTransient(err) {
		t.Fatalf("expected transient error, got %v", err)
	}
	if len(err.Error()) > maxErrorBodyBytes+128 {
		t.Fatalf("error body was not bounded: length %d", len(err.Error()))
	}
}
