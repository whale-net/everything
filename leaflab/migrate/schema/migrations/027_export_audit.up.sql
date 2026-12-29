-- Migration 026: append-only audit log for export requests (including refused
-- requests). Stores identity and request metadata only; never stores raw
-- credentials or token values.

CREATE TABLE leaflab_export_audit (
    id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    requested_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    user_id        BIGINT,
    oidc_sub       TEXT,
    credential_id  UUID,
    selection_json JSONB,
    range_start    TIMESTAMPTZ,
    range_end      TIMESTAMPTZ,
    time_zone      TEXT,
    format         TEXT,
    row_count      BIGINT,
    outcome        TEXT        NOT NULL,
    error_code     TEXT
);

CREATE INDEX leaflab_export_audit_requested_at ON leaflab_export_audit(requested_at DESC);
CREATE INDEX leaflab_export_audit_credential_id ON leaflab_export_audit(credential_id)
    WHERE credential_id IS NOT NULL;
