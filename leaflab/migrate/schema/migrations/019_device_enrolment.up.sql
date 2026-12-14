-- Migration 019: per-board device enrolment, credentials, dev firmware offers
-- and firmware reports. Additive only; nothing reads these tables yet.
-- Secrets are stored only as hashes.

CREATE TABLE enrolment_code (
    enrolment_code_id  BIGSERIAL   PRIMARY KEY,
    code_hash          TEXT        NOT NULL UNIQUE,
    kind               TEXT        NOT NULL CHECK (kind IN ('enrol', 'repair')),
    issuer_leaflab_user_id BIGINT  NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    board_id           BIGINT      REFERENCES board(board_id),
    issued_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at         TIMESTAMPTZ NOT NULL,
    failed_attempts    INT         NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    consumed_at        TIMESTAMPTZ,
    invalidated_at     TIMESTAMPTZ,
    CHECK ((kind = 'repair') = (board_id IS NOT NULL)),
    CHECK (expires_at > issued_at)
);
CREATE INDEX idx_enrolment_code_issuer ON enrolment_code(issuer_leaflab_user_id);

CREATE TABLE device_credential (
    device_credential_id BIGSERIAL PRIMARY KEY,
    board_id           BIGINT      NOT NULL REFERENCES board(board_id),
    credential_hash    TEXT        NOT NULL,
    valid_from         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    valid_to           TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_device_credential_current
    ON device_credential(board_id) WHERE valid_to IS NULL;
CREATE INDEX idx_device_credential_hash
    ON device_credential(credential_hash) WHERE valid_to IS NULL;

CREATE TABLE firmware_offer (
    firmware_offer_id  BIGSERIAL   PRIMARY KEY,
    board_id           BIGINT      NOT NULL REFERENCES board(board_id),
    channel            TEXT        NOT NULL CHECK (channel IN ('dev', 'prod')),
    build_number       BIGINT      NOT NULL,
    image_sha256       TEXT        NOT NULL,
    size_bytes         BIGINT      NOT NULL CHECK (size_bytes > 0),
    download_location  TEXT        NOT NULL,
    queued_by_leaflab_user_id BIGINT NOT NULL REFERENCES leaflab_user(leaflab_user_id),
    queued_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    superseded_at      TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_firmware_offer_current
    ON firmware_offer(board_id, channel) WHERE superseded_at IS NULL;

CREATE TABLE board_firmware_report (
    board_firmware_report_id BIGSERIAL PRIMARY KEY,
    board_id           BIGINT      NOT NULL REFERENCES board(board_id),
    reported_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    running_build      BIGINT,
    hardware_target    TEXT,
    trust_anchor_marker TEXT,
    anti_rollback_mark BIGINT,
    dev_ota            BOOLEAN     NOT NULL DEFAULT FALSE,
    last_update_result TEXT        CHECK (last_update_result IN ('applied', 'rejected', 'download_failed', 'rolled_back')),
    last_update_reason TEXT,
    login_kind         TEXT        NOT NULL CHECK (login_kind IN ('own', 'shared')),
    last_connect_at    TIMESTAMPTZ
);
CREATE INDEX idx_board_firmware_report_board
    ON board_firmware_report(board_id, reported_at DESC);
