-- App Registry — per-platform records for binary artifacts
--
-- binary_platform: append-only facts (not SCD2), one row per OS/arch a binary
-- artifact version publishes. sha256 is a download checksum only; it is never
-- stored in artifact.digest and never used as a content-addressing key.
-- artifact.storage_prefix: S3 prefix of the version; NULL = legacy bare-name
-- layout "<app>/<version>/".
CREATE TABLE binary_platform (
    binary_platform_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    artifact_id        UUID NOT NULL REFERENCES artifact (artifact_id),
    os                 TEXT NOT NULL,
    arch               TEXT NOT NULL,
    sha256             TEXT NOT NULL,
    object_key         TEXT NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT binary_platform_unique UNIQUE (artifact_id, os, arch)
);

ALTER TABLE artifact ADD COLUMN storage_prefix TEXT;
