-- Storage for sign-ins that renew their access tokens (libs/go/auth,
-- signin.go).
--
-- Access tokens stay rows in mcp_bound_credential, which every deployed
-- server already checks for expiry and revocation. Renewal tokens have their
-- own table on purpose: a server accepts any live row of mcp_credential or
-- mcp_bound_credential as a bearer token, so never write one there.
--
-- Not SCD2: a sign-in is renewed in place and ended once.
CREATE TABLE mcp_sign_in (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    identity        TEXT        NOT NULL,
    persona         TEXT        NOT NULL CHECK (persona <> ''),
    -- The canonical URL, filters included, that its access tokens work for.
    resource        TEXT        NOT NULL CHECK (resource <> ''),
    -- The only OAuth client that may renew it.
    client_id       TEXT        NOT NULL CHECK (client_id <> ''),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- Equals created_at until the first renewal. The sign-in lapses a fixed
    -- time after this; a lapse is not recorded as an end.
    last_renewed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ended_at        TIMESTAMPTZ,
    end_reason      TEXT        CHECK (end_reason IN ('revoked', 'reused')),
    CHECK ((ended_at IS NULL) = (end_reason IS NULL))
);

CREATE INDEX mcp_sign_in_identity ON mcp_sign_in(identity) WHERE ended_at IS NULL;

ALTER TABLE mcp_bound_credential
    -- NULL for a credential that is not an access token of a sign-in.
    ADD COLUMN sign_in_id UUID REFERENCES mcp_sign_in(id),
    ADD CONSTRAINT mcp_bound_credential_sign_in_expires
        CHECK (sign_in_id IS NULL OR expires_at IS NOT NULL);

CREATE INDEX mcp_bound_credential_sign_in ON mcp_bound_credential(sign_in_id) WHERE sign_in_id IS NOT NULL;

-- One row per token pair issued. Keep replaced rows while the sign-in lives:
-- detecting late reuse needs them.
CREATE TABLE mcp_renewal_token (
    token_hash    TEXT        PRIMARY KEY,
    sign_in_id    UUID        NOT NULL REFERENCES mcp_sign_in(id),
    -- Order of the pair within its sign-in, from 1.
    seq           BIGINT      NOT NULL CHECK (seq > 0),
    -- The access token issued in the same pair.
    credential_id UUID        NOT NULL UNIQUE REFERENCES mcp_bound_credential(id),
    -- First successful renewal with this token. Being replaced is not use.
    used_at       TIMESTAMPTZ,
    replaced_at   TIMESTAMPTZ,
    -- seq of the pair that replaced it: pairs issued since have this or higher.
    replaced_by   BIGINT      CHECK (replaced_by > seq),
    UNIQUE (sign_in_id, seq),
    CHECK ((replaced_at IS NULL) = (replaced_by IS NULL)),
    CHECK (used_at IS NULL OR replaced_at IS NOT NULL)
);

-- One live credential per (identity, name); unnamed rows never collide.
-- An expired row still holds its name until it is revoked.
CREATE UNIQUE INDEX mcp_bound_credential_identity_name_live
    ON mcp_bound_credential(identity, name)
    WHERE revoked_at IS NULL AND name IS NOT NULL;
