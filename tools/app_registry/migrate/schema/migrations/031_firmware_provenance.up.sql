-- App Registry -- provenance for signed LeafLab firmware (artifact kind 'firmware').
--
-- One immutable row per firmware artifact; there is no update path (yank uses
-- artifact yank). image_sha256 is the firmware image's own hash and is never
-- derived from artifact.digest or the CAS blob key. trust_anchor_marker is an
-- opaque value; NULL means absent. hardware_target is stored verbatim.
CREATE TABLE firmware_provenance (
    firmware_provenance_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    artifact_id          UUID NOT NULL UNIQUE REFERENCES artifact (artifact_id),
    app_id               UUID NOT NULL REFERENCES app (app_id),
    build_number         BIGINT NOT NULL,
    git_commit           TEXT NOT NULL,
    signature_digest     TEXT NOT NULL,
    key_slot_id          TEXT NOT NULL,
    channel              TEXT NOT NULL,
    hardware_target      TEXT NOT NULL,
    image_size           BIGINT NOT NULL CHECK (image_size >= 0),
    trust_anchor_marker  TEXT,
    image_sha256         TEXT NOT NULL,
    storage_bucket       TEXT NOT NULL,
    storage_key          TEXT NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT firmware_provenance_app_build_unique UNIQUE (app_id, build_number)
);

CREATE INDEX firmware_provenance_app_build_idx ON firmware_provenance (app_id, build_number);
CREATE INDEX firmware_provenance_sha256_idx ON firmware_provenance (image_sha256);
