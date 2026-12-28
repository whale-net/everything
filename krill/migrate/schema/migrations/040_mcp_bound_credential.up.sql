-- Storage for MCP tokens and sign-in codes that work for one URL only
-- (libs/go/auth, bound.go and bound_authcode.go).
--
-- Bound rows have their own tables on purpose. A server that predates this
-- migration checks only token_hash and revoked_at on mcp_credential, so a
-- resource column there would be ignored during a rollout or after a
-- rollback, and the token would work everywhere. Never write a bound token to
-- mcp_credential or a bound code to mcp_auth_code.
--
-- Not SCD2: like mcp_credential, a row is minted and then closed once.
CREATE TABLE mcp_bound_credential (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    identity     TEXT        NOT NULL,
    token_hash   TEXT        NOT NULL UNIQUE,
    persona      TEXT        NOT NULL CHECK (persona <> ''),
    -- The canonical URL, filters included, that the token works for.
    resource     TEXT        NOT NULL CHECK (resource <> ''),
    -- How the row was created, e.g. 'sign_in'.
    origin       TEXT        NOT NULL,
    name         TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ,
    -- NULL never expires.
    expires_at   TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);

CREATE INDEX mcp_bound_credential_token_hash ON mcp_bound_credential(token_hash) WHERE revoked_at IS NULL;
CREATE INDEX mcp_bound_credential_identity ON mcp_bound_credential(identity);

CREATE TABLE mcp_bound_auth_code (
    code_hash             TEXT        PRIMARY KEY,
    client_id             TEXT        NOT NULL,
    redirect_uri          TEXT        NOT NULL,
    identity              TEXT        NOT NULL,
    code_challenge        TEXT        NOT NULL,
    code_challenge_method TEXT        NOT NULL,
    expires_at            TIMESTAMPTZ NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    persona               TEXT,
    resource              TEXT        NOT NULL CHECK (resource <> '')
);

CREATE INDEX mcp_bound_auth_code_expires_at ON mcp_bound_auth_code(expires_at);

-- How an unbound credential was created. NULL means the row predates this
-- column or was written by a server that does not know it.
ALTER TABLE mcp_credential ADD COLUMN origin TEXT;
