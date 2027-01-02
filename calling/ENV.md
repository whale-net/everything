# calling — Environment Variables

## server

| Variable | Default | Description |
|----------|---------|-------------|
| `CALLING_SERVER_ADDR` | `:8080` | Address the HTTP server listens on |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | *(injected by Helm)* | OTLP collector for logs and traces |

## migrate

| Variable | Default | Description |
|----------|---------|-------------|
| `PG_DATABASE_URL` | *(required unless `DB_*` is set)* | Postgres connection string |
| `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_SSL_MODE` | `localhost`, `5432`, `postgres`, `""`, `postgres`, `disable` | Used only when `PG_DATABASE_URL` is unset |
| `MIGRATE_AUTO_DOWN` | `false` | Allow an automatic rollback when the DB is ahead of this image. See `libs/go/migrate/README.md` |
| `MIGRATE_BYPASS_VERSION` | off | Ceiling for an additive-only DB-ahead state. See `libs/go/migrate/README.md` |
