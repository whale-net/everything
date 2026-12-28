-- Destroys every bound token and pending bound code; their holders sign in
-- again. Never copy these rows into mcp_credential or mcp_auth_code: that
-- would turn a token limited to one URL into one that works everywhere.
ALTER TABLE mcp_credential DROP COLUMN IF EXISTS origin;
DROP TABLE IF EXISTS mcp_bound_auth_code;
DROP TABLE IF EXISTS mcp_bound_credential;
