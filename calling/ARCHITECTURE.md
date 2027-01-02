# calling — Architecture

## Shape

One server binary (`server`) and one migration job (`migrate`), both in the
`calling` Helm chart. The server runs two replicas behind an ingress; the
real host name is chart configuration.

Postgres is the only store. There is no Temporal and no second service.
Later Tasks that need periodic work (for example, ending calls that outlived
their ring time and maximum length) use a sweep inside the server, not a
workflow engine.

## Packages

| Path | Role |
|------|------|
| `server/` | HTTP service: `/health`, the operator page routes, OpenTelemetry wrapping, graceful shutdown |
| `ui/` | Operator page: testers, start a call, stop all, call list. Every route requires the operator role |
| `migrate/` | Migration CLI over `libs/go/migrate` |
| `migrate/schema/` | Embedded golang-migrate SQL. Migration 001 holds `ui_sessions`, the operator's sign-in sessions (`libs/go/htmxauth/db_session.go`) |

## Observability

The server calls `logging.Configure` with OTLP and tracing enabled, and
`logging.Shutdown` runs before the process exits (see
`docs/skills/architecture-observability/SKILL.md`).

## Out of scope

No Twilio, Keycloak or whagent-net code. No abstraction for other speech
providers or for inbound calls.
