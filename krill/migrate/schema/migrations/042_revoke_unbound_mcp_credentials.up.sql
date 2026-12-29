-- Revokes every live MCP credential that is not tied to one URL. The MCP server
-- accepts only URL-bound tokens (mcp_bound_credential), which stay valid.
-- Pending unbound sign-in codes go too, so none can still become a credential.
UPDATE mcp_credential SET revoked_at = NOW() WHERE revoked_at IS NULL;
DELETE FROM mcp_auth_code;
