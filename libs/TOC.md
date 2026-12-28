# Shared Libraries — TOC

## Python Libraries (`libs/python/`)

| Library | Purpose | Docs |
|---------|---------|------|
| `alembic` | Consolidated database migration framework (no alembic.ini needed) | [README](python/alembic/README.md) |
| `cli` | Typer-based CLI framework with shared components | [README](python/cli/README.md) |
| `gunicorn` | Gunicorn server utilities | [README](python/gunicorn/README.md) |
| `logging` | OTLP-first structured logging with auto-detection | [README](python/logging/README.md) |
| `openapi_gen` | OpenAPI client code generation utilities | [README](python/openapi_gen/README.md) |
| `rmq` | RabbitMQ connection and messaging | [README](python/rmq/README.md) |
| `retry` | Retry with exponential backoff | [README](python/retry/README.md) |

## Go Libraries (`libs/go/`)

| Library | Purpose | Docs |
|---------|---------|------|
| `grpcauth` | gRPC authentication/authorization: server-side JWT interceptors and client-side credential helpers, with a `none` dev mode requiring no Keycloak; also ships a delegated-grant credential source (per-user Keycloak `offline_access` grants for non-interactive scheduled agents, e.g. Temporal Activities) with `grpcauth/pgstore` as its pgx-backed reference `Store` — a separate `go_library` target (same divergent-BUILD-shape pattern as `htmxui`'s row below), keeping core `grpcauth` free of any Postgres dependency; schema is applied by the consuming domain's own migration | [README](go/grpcauth/README.md), [KEYCLOAK](go/grpcauth/KEYCLOAK.md) |
| `htmxauth` | HTMX authentication (OIDC + no-auth modes) | [README](go/htmxauth/README.md) |
| `htmxbase` | HTMX base template and layout utilities | [README](go/htmxbase/README.md) |
| `htmxsse` | Server-sent events over RabbitMQ for HTMX live updates with reconnect baseline suppression | [README](go/htmxsse/README.md) |
| `htmxui` | Shared HTMX UI primitives/chrome/themes (`templ_library` BUILD shape — diverges from `htmxauth`/`htmxbase`'s plain `go_library`) | [README](go/htmxui/README.md), [ARCHITECTURE](go/htmxui/ARCHITECTURE.md) |
| `logging` | Go structured logging | [README](go/logging/README.md) |
| `auth` | OAuth2 authorization-server front end for MCP servers — RFC 9728/8414 discovery metadata, RFC 7591 dynamic client registration, and a DB-backed mint/verify/revoke/list lifecycle for the opaque bearer credential it issues, plus opt-in stores for credentials and sign-in codes that work for one URL only; the caller's identity comes from a pluggable, already-established-session `CallerResolver`, never a fresh verification against an external IdP; schema is applied by the consuming domain's own migration | [README](go/auth/README.md) |
| `mcpobs` | Shared MCP tracing/logging middleware — server-side per-tool-call span/log wrapper (each call its own trace, since the transport roots tool contexts at the session's `initialize` request) and client-side trace-propagating transport wrap | [README](go/mcpobs/README.md) |
| `migrate` | Postgres schema migration CLI/library (history tracking, rollback detection) | [README](go/migrate/README.md) |
| `monty` | Go client for the Monty Python sandbox — runs untrusted snippets in a crash-isolated worker and returns values, printed output and Python exceptions; one API over two transports, a pooled local `monty subprocess` child and a `monty-server` WebSocket in `monty/remote` (separate `go_library` so the core carries no WebSocket dependency, same divergent-BUILD-shape pattern as `grpcauth/pgstore`'s row above); speaks Monty's public protobuf parent/worker schema, vendored at `monty/protos` | [README](go/monty/README.md), [DESIGN](go/monty/DESIGN.md) |
| `rmq` | RabbitMQ connection, publishing, and consumption with automatic channel recovery | [README](go/rmq/README.md) |
| `temporal` | Temporal SDK client/worker bootstrap, env config, logging bridge | [README](go/temporal/README.md) |
