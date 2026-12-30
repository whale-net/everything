# `leaflab-mcp`

Stateless streamable-HTTP MCP server for LeafLab. Lets an AI agent answer questions about locations, sensors, and readings as a signed-in user without direct database access. Its current tools are all read-only.

For configuration variables see [`ENV.md`](ENV.md). For bulk notebook downloads (CSV/Parquet) see [`../EXPORT.md`](../EXPORT.md).

## Connecting an MCP Client over HTTPS

Point your MCP client at the deployed HTTPS endpoint (default host in release metadata: `https://leaflab-mcp.whalenet.dev`, configured via `MCP_PUBLIC_URL`):

- **Transport:** Stateless streamable HTTP (no per-connection session affinity; requests can land on any replica).
- **Authentication:** `Authorization: Bearer <token>` header only. Tokens passed in URL query parameters are rejected.
- **Credential origin:** Accepts only agent (`sign_in`) credentials. Notebook (`named`) credentials and credentials without an origin tag are rejected with HTTP `403`.

## Sign-in Discovery Flow

When both `MCP_PUBLIC_URL` and `OIDC_ISSUER` are set, `leaflab-mcp` serves unauthenticated RFC 9728 protected-resource metadata at:

```
GET /.well-known/oauth-protected-resource
```

The JSON response advertises:

- `resource` — `MCP_PUBLIC_URL` (trailing slash trimmed)
- `authorization_servers` — `[OIDC_ISSUER]` (trailing slash trimmed)
- `bearer_methods_supported` — `["header"]`
- `resource_name` — `"LeafLab MCP"`

Delegated grant consent itself runs in `leaflab-ui` via `libs/go/grpcauth/grantflow` using the dedicated grant client (`GRANT_OIDC_CLIENT_ID`, `GRANT_OIDC_CLIENT_SECRET`, `GRANT_REDIRECT_URI`, `GRANT_ENCRYPTION_KEY`; see [`../ui/ENV.md`](../ui/ENV.md)). The grant client must not be the UI's own (`OIDC_CLIENT_ID`); without a separate one, agent access is unavailable under OIDC (see [`ENV.md`](ENV.md)).

## Read-Only Tools

`leaflab-mcp` exposes four read-only tools and currently registers no write tools. A call naming an unknown tool fails.

| Tool | Purpose | Key behavior |
| --- | --- | --- |
| `find_locations` | Search locations via `GetRegionTree` | Returns `id`, `full_path`, and `owner_display_name` (never email or `oidc_sub`). |
| `find_sensors` | Search sensors via `ListSensors` | Current placement only, including descendant locations. |
| `reading_summary` | Summarize readings via `QueryReadings` | Returns highest, lowest, and average in one call with unit, timestamp & sensor of extremum, resolved start/end/zone, and no-data/excluded/inferred-placement notes. |
| `reading_series` | Fetch time-series points via `QueryReadings` | Default `max_points=200`, max `1000` (refuses `>1000`). Covers the whole range and reports bucket width and excluded count. |

Period resolution uses the fallback chain: explicit request zone → user's saved zone (`GetUserSettings`) → `UTC`.

## Change Access

An agent credential is read-only unless its owner allows changes on `leaflab-ui`'s `/agents` page; no token or agent can grant it. `leaflab-mcp` reads it on every request (`CallerIdentity.HasChangeAccess`), and `leaflab-api` refuses a write by a credential without it. Withdrawing it applies to the next call.

### Write tools

Register every tool that changes anything with `AddWriteTool` (`write.go`), never `mcp.AddTool`:

- Without change access the call fails and the handler never runs, even for owners and admins.
- With it, the handler's `leaflab-api` calls carry the agent's own credential instead of the grant token, so the API checks its change access and its owner's rights. Reads keep the grant token.
- Only board, sensor and location configuration RPCs (`ConfigurationRPCs`) can be registered; anything else, including firmware, owner and credential actions, panics at startup.

A caller with no current consent (including one whose grant predates the separate grant client) gets a 401 saying to consent again in the web UI.

## Revoking Credentials

Signed-in users can view and revoke their own agent (`sign_in`) credentials in `leaflab-ui` at **`/agents`**. Revoking a credential immediately rejects its next call while leaving other credentials working.

## `leaflab-mcp` vs `leaflab-data`

Use `leaflab-mcp` for user-facing questions about readings. Use the `leaflab-data` Postgres MCP plugin only for restricted SQL exploration against the database.

| | `leaflab-mcp` | `leaflab-data` |
| --- | --- | --- |
| **Audience** | End users and user-delegated agents | Developers / operators debugging data |
| **Access path** | HTTPS → `leaflab-api` gRPC (read-only) | Restricted SQL straight to PostgreSQL (`--access-mode=restricted`) |
| **Identity** | Signed-in user via `sign_in` Bearer token | Database connection URI (`LEAFLAB_DEV_DATABASE_URI` / `LEAFLAB_PROD_DATABASE_URI` or local tilt default) |
| **Safety guarantees** | Read-only tools, no write RPCs allowed for grant client, no email/`oidc_sub` exposed, OTLP tool-call spans | Read-only DB role/access mode; sees raw schema tables |
| **Configuration** | [`ENV.md`](ENV.md) | [`../ENV.md`](../ENV.md) |
