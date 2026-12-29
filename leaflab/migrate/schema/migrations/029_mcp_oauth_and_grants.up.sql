-- Migration 029: OAuth2 authorization-server tables for libs/go/auth
-- (mcp_oauth_client, mcp_auth_code) and delegated grant storage for
-- libs/go/grpcauth/grantflow (grpcauth_delegated_grant).

CREATE TABLE IF NOT EXISTS mcp_oauth_client (
    client_id  TEXT        PRIMARY KEY,
    metadata   JSONB       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS mcp_auth_code (
    code_hash             TEXT        PRIMARY KEY,
    client_id             TEXT        NOT NULL,
    redirect_uri          TEXT        NOT NULL,
    identity              TEXT        NOT NULL,
    code_challenge        TEXT        NOT NULL,
    code_challenge_method TEXT        NOT NULL,
    expires_at            TIMESTAMPTZ NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS mcp_auth_code_expires_at ON mcp_auth_code(expires_at);

CREATE TABLE IF NOT EXISTS grpcauth_delegated_grant (
    subject        TEXT        NOT NULL,
    grant_key      TEXT        NOT NULL,
    token_material BYTEA       NOT NULL,
    status         TEXT        NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subject, grant_key)
);
