-- Ends every sign-in; their holders sign in again. The access tokens are
-- revoked, not just unlinked, because nothing could end them together
-- afterwards. Their rows keep expires_at. Never copy a renewal token into
-- another table: a server would accept it as a bearer token.
UPDATE mcp_bound_credential SET revoked_at = NOW()
WHERE sign_in_id IS NOT NULL AND revoked_at IS NULL;

DROP TABLE IF EXISTS mcp_renewal_token;
DROP INDEX IF EXISTS mcp_bound_credential_identity_name_live;
ALTER TABLE mcp_bound_credential DROP CONSTRAINT IF EXISTS mcp_bound_credential_sign_in_expires;
ALTER TABLE mcp_bound_credential DROP COLUMN IF EXISTS sign_in_id;
DROP TABLE IF EXISTS mcp_sign_in;
