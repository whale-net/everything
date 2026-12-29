# leaflab-mcp Environment Variables

`leaflab-mcp` is configured exclusively through environment variables.

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `LEAFLAB_MCP_ADDR` | No | `:8082` | TCP listen address for the stateless streamable-HTTP MCP server. |
| `PG_DATABASE_URL` | Yes | — | Postgres connection URL backing the `leaflab_api_token` credential store (migration 021/028). |
| `LEAFLAB_API_URL` | No | `leaflab-api:50051` | gRPC endpoint for `leaflab-api`. |
| `GRPC_AUTH_MODE` | No | `none` | gRPC auth forwarding mode passed to `grpcauth.NewUserTokenDialOption` (`none` or `oidc`). |
| `MCP_PUBLIC_URL` | No (set in deployed envs) | — | Public HTTPS host/URL of `leaflab-mcp` (e.g. `https://leaflab-mcp.whalenet.dev`). Advertised as `resource` in `/.well-known/oauth-protected-resource` when paired with `OIDC_ISSUER`. Unset omits the discovery endpoint. |
| `OIDC_ISSUER` | No (set in deployed envs) | — | OIDC provider realm/authorization server URL (e.g. `https://<idp>/realms/<realm>`). Advertised in `authorization_servers` at `/.well-known/oauth-protected-resource` when paired with `MCP_PUBLIC_URL`. |
| `LOG_LEVEL` | No | `info` | Minimum log level (`debug`, `info`, `warn`, `error`). |

## OAuth Discovery

When both `MCP_PUBLIC_URL` and `OIDC_ISSUER` are set, `leaflab-mcp` serves unauthenticated RFC 9728 protected-resource metadata at `/.well-known/oauth-protected-resource`, returning JSON with:

- `resource`: `MCP_PUBLIC_URL` (trailing slash trimmed)
- `authorization_servers`: `[OIDC_ISSUER]` (trailing slash trimmed)
- `bearer_methods_supported`: `["header"]`
- `resource_name`: `"LeafLab MCP"`

## Related `grantflow` Variables (`leaflab-ui`)

`leaflab-mcp` itself does not run the OAuth consent flow; delegated grant consent runs in `leaflab-ui` via `libs/go/grpcauth/grantflow` using:

- `GRANT_OIDC_CLIENT_ID` (fallback: `GRANT_CLIENT_ID`)
- `GRANT_OIDC_CLIENT_SECRET` (fallback: `GRANT_CLIENT_SECRET`)
- `GRANT_REDIRECT_URI` (e.g. `https://leaflab.whalenet.dev/agents/consent/callback`)
- `GRANT_ENCRYPTION_KEY`

See [`../ui/ENV.md`](../ui/ENV.md) for details on configuring the dedicated grant client.

## Observability

Standard OpenTelemetry environment variables are handled automatically by `libs/go/logging`:

- `OTEL_EXPORTER_OTLP_ENDPOINT` — OTLP collector endpoint for logs and traces.
- `OTEL_EXPORTER_OTLP_HEADERS` — optional headers for the OTLP exporter.
- `OTEL_SDK_DISABLED` — set to `true` to disable OpenTelemetry export.
