# leaflab-device-api — Environment Variables

> Read this when configuring, deploying, or debugging `leaflab-device-api`.

| Variable | Default | Description |
|----------|---------|-------------|
| `HOST` | `0.0.0.0` | HTTP listen address |
| `PORT` | `8080` | HTTP listen port |
| `PG_DATABASE_URL` | `""` | PostgreSQL connection string (leaflab database) |

Logging/tracing export uses the shared `libs/go/logging` OTLP variables.
