-- Migration 021: opaque API tokens minted in the LeafLab UI, accepted by
-- leaflab-api alongside Keycloak JWTs. Only SHA-256 hashes are stored.
-- Column layout follows libs/go/auth's schema contract (with the optional
-- name column); identity is the owner's OIDC sub.

CREATE TABLE leaflab_api_token (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    identity     TEXT        NOT NULL,
    token_hash   TEXT        NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    name         TEXT
);
CREATE INDEX leaflab_api_token_hash ON leaflab_api_token(token_hash) WHERE revoked_at IS NULL;
CREATE INDEX leaflab_api_token_identity ON leaflab_api_token(identity);
CREATE UNIQUE INDEX leaflab_api_token_identity_name_live
    ON leaflab_api_token(identity, name)
    WHERE revoked_at IS NULL AND name IS NOT NULL;
