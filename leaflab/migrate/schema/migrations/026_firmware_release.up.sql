-- Migration 026: LeafLab's imported copy of production firmware releases and
-- per-board owner approvals. Additive only. No URLs are stored: the image is
-- located by LeafLab's own object key.

CREATE TABLE firmware_release (
    firmware_release_id  BIGSERIAL   PRIMARY KEY,
    build_number         BIGINT      NOT NULL UNIQUE CHECK (build_number > 0),
    hardware_target      TEXT        NOT NULL CHECK (hardware_target <> ''),
    trust_anchor_marker  TEXT        NOT NULL CHECK (trust_anchor_marker <> ''),
    signing_key_slot     INT         NOT NULL CHECK (signing_key_slot >= 0),
    -- Digest of the whole signed image file.
    image_sha256         TEXT        NOT NULL CHECK (image_sha256 ~ '^[0-9a-f]{64}$'),
    -- Size and digest of the payload after the signed header, as offered to boards.
    payload_size_bytes   BIGINT      NOT NULL CHECK (payload_size_bytes > 0),
    payload_sha256       TEXT        NOT NULL CHECK (payload_sha256 ~ '^[0-9a-f]{64}$'),
    git_commit           TEXT        NOT NULL,
    object_key           TEXT        NOT NULL CHECK (object_key <> '' AND position('://' IN object_key) = 0),
    registry_artifact_id TEXT        NOT NULL UNIQUE CHECK (registry_artifact_id <> ''),
    published_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    withdrawn_at         TIMESTAMPTZ,
    withdrawn_by         TEXT,
    withdraw_reason      TEXT,
    CHECK ((withdrawn_at IS NULL) = (withdrawn_by IS NULL)),
    CHECK ((withdrawn_at IS NULL) = (withdraw_reason IS NULL))
);
CREATE INDEX idx_firmware_release_published
    ON firmware_release(hardware_target, build_number DESC) WHERE withdrawn_at IS NULL;

-- A release row may only be withdrawn, once. Deleting one would let its build
-- number be reused.
CREATE FUNCTION firmware_release_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'firmware_release rows cannot be deleted'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.withdrawn_at IS NOT NULL
       OR (to_jsonb(NEW) - ARRAY['withdrawn_at', 'withdrawn_by', 'withdraw_reason'])
          IS DISTINCT FROM
          (to_jsonb(OLD) - ARRAY['withdrawn_at', 'withdrawn_by', 'withdraw_reason']) THEN
        RAISE EXCEPTION 'firmware_release rows are immutable except for one withdrawal'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER firmware_release_guard
    BEFORE UPDATE OR DELETE ON firmware_release
    FOR EACH ROW EXECUTE FUNCTION firmware_release_guard();

CREATE TABLE firmware_release_approval (
    firmware_release_approval_id BIGSERIAL PRIMARY KEY,
    board_id             BIGINT      NOT NULL REFERENCES board(board_id),
    firmware_release_id  BIGINT      NOT NULL REFERENCES firmware_release(firmware_release_id),
    approved_by_leaflab_user_id BIGINT NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    approved_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    state                TEXT        NOT NULL DEFAULT 'pending'
                         CHECK (state IN ('pending', 'installed', 'cancelled', 'superseded')),
    state_changed_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX uq_firmware_release_approval_pending
    ON firmware_release_approval(board_id) WHERE state = 'pending';
CREATE INDEX idx_firmware_release_approval_release
    ON firmware_release_approval(firmware_release_id) WHERE state = 'pending';
