# leaflab-mcp Environment Variables

`leaflab-mcp` is configured exclusively through environment variables.

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `LEAFLAB_MCP_ADDR` | No | `:8082` | TCP listen address for the stateless streamable-HTTP MCP server. |
| `PG_DATABASE_URL` | Yes | — | Postgres connection URL backing the `leaflab_api_token` credential store (migration 021/028). |
| `LEAFLAB_API_URL` | No | `leaflab-api:50051` | gRPC endpoint for `leaflab-api`. |
| `GRPC_AUTH_MODE` | No | `none` | gRPC auth forwarding mode passed to `grpcauth.NewUserTokenDialOption` (`none` or `oidc`). |
| `LOG_LEVEL` | No | `info` | Minimum log level (`debug`, `info`, `warn`, `error`). |

Standard OpenTelemetry environment variables (`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SDK_DISABLED`, etc.) are handled automatically by `libs/go/logging`.
