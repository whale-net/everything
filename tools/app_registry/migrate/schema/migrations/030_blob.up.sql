-- App Registry -- content-addressed blobs and generic version->blob references.
--
-- blob: one row per stored object, keyed by "sha256:<64 lowercase hex>" of the
-- exact stored bytes. Separate from artifact.digest, which blob code never
-- reads or writes.
-- artifact_version_blob: an artifact version's (role, blob) list; role is a
-- free-form label (platform, file name such as "checksums.txt").
CREATE TABLE blob (
    digest     TEXT PRIMARY KEY CHECK (digest ~ '^sha256:[0-9a-f]{64}$'),
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    media_kind TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE artifact_version_blob (
    artifact_id UUID NOT NULL REFERENCES artifact (artifact_id),
    role        TEXT NOT NULL CHECK (role <> ''),
    blob_digest TEXT NOT NULL REFERENCES blob (digest),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (artifact_id, role)
);

CREATE INDEX artifact_version_blob_digest_idx ON artifact_version_blob (blob_digest);
