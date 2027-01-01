# leaflab-ui — Environment Variables

> Read this when configuring, deploying, or debugging `leaflab-ui`.

| Variable | Default | Description |
|----------|---------|--------------|
| `HOST` | `0.0.0.0` | HTTP listen address |
| `PORT` | `8000` | HTTP listen port |
| `AUTH_MODE` | `none` | `none` or `oidc`. `none` treats every request as a fixed dev user (`htmxauth.AllRoles`) — for local development only; `leaflab/Tiltfile` uses it. Under `none` only, `?dev_user=friend` (or the `htmxauth_dev_user` cookie) selects the second Tilt user `dev-user`/`dev-friend` seeded by `leaflab/Tiltfile`; the override is ignored under `oidc`. **No deployed configuration should set `AUTH_MODE=none`** — see "M1 auth posture" below. |
| `SECRET_KEY` | `dev-secret-key-change-in-production` | Session encryption key. Encrypts refresh tokens at rest in `ui_sessions` and signs the short-lived OAuth-state cookie. Must be set to a real secret in any deployed environment. |
| `OIDC_ISSUER` | `""` | OIDC provider realm URL. Required when `AUTH_MODE=oidc`. Also sent as setup help's `on_behalf_of.iss`, so with setup help on it must be byte-identical to whagent-net `api`'s `WHAGENT_OIDC_ISSUER` and `leaflab-api`'s `GRPC_OIDC_ISSUER` (local Tilt uses `dev-issuer`). |
| `OIDC_CLIENT_ID` | `""` | **This UI's own** OIDC client ID — distinct from `leaflab-api`'s (`leaflab/api/ENV.md`'s `GRPC_OIDC_CLIENT_ID`). Required when `AUTH_MODE=oidc`. |
| `OIDC_CLIENT_SECRET` | `""` | This UI's OIDC client secret. Required when `AUTH_MODE=oidc`. |
| `OIDC_REDIRECT_URI` | `http://localhost:8000/auth/callback` | Must exactly match a Valid Redirect URI registered on this UI's OIDC client: `<host>/auth/callback`. |
| `PG_DATABASE_URL` | `""` | PostgreSQL connection string, e.g. `postgres://user:pass@host:5432/leaflab?sslmode=disable`. **Always required** (NFR3) — leaflab-ui hard-fails at startup without it, naming DB-backed sessions as the reason; it never falls back to cookie-only sessions the way `manmanv2/ui` does. Backs both `libs/go/htmxauth`'s session store (`ui_sessions` table, migration 014) and the `leaflab_user` upsert (FR2, migration 013). |
| `LEAFLAB_API_URL` | `leaflab-api:50051` | `leaflab-api`'s gRPC address. |
| `RABBITMQ_URL` | `""` | Optional AMQP URL (same broker and vhost as `leaflab-processor`) for board events, which push sensor-change updates to open board pages. See "Board events" below. |
| `GRPC_AUTH_MODE` | `none` | `none` or `oidc` — see `libs/go/grpcauth`. Controls whether the signed-in user's access token is attached to outgoing `leaflab-api` calls. |
| `GRPC_OIDC_CLIENT_ID` | `GRANT_OIDC_CLIENT_ID` | Optional expected OIDC audience (`aud`) when verifying the read-only grant-client JWT exchanged for `GET /api/v1/export`. |
| `GRANT_OIDC_CLIENT_ID` | `""` | Keycloak login client for agent and export grants (`libs/go/grpcauth/grantflow`). Must differ from `OIDC_CLIENT_ID` and stay out of `GRPC_WRITE_CLIENT_IDS`. Falls back to `GRANT_CLIENT_ID`. See "Dedicated grant client" below. |
| `GRANT_OIDC_CLIENT_SECRET` | `""` | Client secret for `GRANT_OIDC_CLIENT_ID`. Falls back to `GRANT_CLIENT_SECRET`. |
| `GRANT_REDIRECT_URI` | `""` | Allow-listed redirect URI for the grant consent callback (e.g. `https://<host>/agents/consent/callback`). |
| `GRANT_ENCRYPTION_KEY` | `""` | Secret used to derive the encryption key for stored delegated grants. Required when any `GRANT_*` variable is set. |
| `MCP_PUBLIC_URL` | `""` | Optional public URL of `leaflab-mcp`. When set, `leaflab-ui` mounts `libs/go/auth`'s OAuth2 authorization-server routes (`/authorize`, `/token`, `/register`, discovery) backed by `mcp_oauth_client` and `mcp_auth_code` (migration 029), issuing `sign_in` credentials in `leaflab_api_token`. |
| `UI_PUBLIC_URL` | Origin of `OIDC_REDIRECT_URI` | Public issuer URL advertised by the mounted `libs/go/auth` OAuth2 authorization server. |
| `LEAFLAB_SETUP_HELP_ENABLED` | `false` (local Tilt: `true`) | Setup help chat switch. Off means no whagent-net call and no new turn; `/help/setup` says "Setup help is switched off." and the menu/flash links are hidden. **Every non-local environment keeps this `false` until the enable gate in [`../SETUP-HELP.md`](../SETUP-HELP.md) is confirmed by a person** (whagent-net private-session restriction verified, brief amendment recorded through krill, board content checked against real hardware). Only `leaflab/Tiltfile` (local) defaults it on. |
| `LEAFLAB_SETUP_HELP_WHAGENT_ADDRESS` | `""` (local Tilt: `whagent-net-api.whagent-net-local-dev.svc.cluster.local:50051`) | whagent-net `api`'s gRPC address (port 50051, not the JWKS port). Empty with the switch on leaves the client unbuilt: startup logs WARN `setup help whagent client unavailable`, each request logs `cause=whagent_misconfigured`, and `/help/setup` shows the unavailable notice. |
| `LEAFLAB_SETUP_HELP_AGENT_ID` | `""` (local Tilt: `leaflab-setup-help`) | whagent agent definition id. Empty gives `cause=whagent_misconfigured`; an id with no current definition is refused by whagent-net `StartSession` (`NotFound`, logged as `setup help start failed` with `cause=session_not_found`) and the page shows the unavailable notice. |
| `LEAFLAB_SETUP_HELP_CLIENT_ID` | `""` (local Tilt: `leaflab-ui-local`) | leaflab-ui's own Keycloak service-account client id (client-credentials grant to whagent-net). Must also appear in whagent-net `api`'s `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`; that service account alone holds realm role `whagent-leaflab-setup-help`. Empty with the switch on logs `setup help whagent client unavailable` at startup and `cause=whagent_misconfigured` per request. |
| `LEAFLAB_SETUP_HELP_CLIENT_SECRET` | `""` (local Tilt: from `.env`, empty default) | Secret for `LEAFLAB_SETUP_HELP_CLIENT_ID`. Never logged. Missing/wrong makes the token endpoint refuse the client-credentials grant; the page shows the unavailable notice and the log records a `setup help ... failed` line with the classified `cause` (`whagent_auth_failed` when whagent-net returns `Unauthenticated`). |
| `LEAFLAB_SETUP_HELP_TOKEN_URL` | `""` (local Tilt: from `.env`, empty default) | Keycloak token endpoint for `LEAFLAB_SETUP_HELP_CLIENT_ID`'s client-credentials grant. Empty with the switch on fails client construction (`TokenURL is required for OIDC service account auth`): startup logs WARN `setup help whagent client unavailable`, each request logs `cause=whagent_misconfigured`, page shows the unavailable notice. |
| `LEAFLAB_SETUP_HELP_DAILY_MESSAGE_LIMIT` | `200` | Daily setup help message cap across all users; unset or invalid falls back to the finite built-in default. At the cap no turn starts and the page says "You have reached today's setup help limit. You can try again at …". |

## Setup help

Setup help delegates each turn to whagent-net's `SessionService` as
leaflab-ui's own service account (client credentials), asserting the
signed-in user as `on_behalf_of` from `OIDC_ISSUER` and their `sub`.
Each user's whagent session id and next turn number live in
`setup_help_conversation`; the daily message limit across all users is counted
in `setup_help_daily_usage` (migration 041).

`LEAFLAB_SETUP_HELP_ENABLED` defaults to `false`, and **must stay off in any
real deployment until whagent-net enforces the transcript read restriction
(147a868c)**: until then any authenticated caller can read any whagent
session, so offering the chat would expose one user's setup conversation to
others. Off means no whagent-net call is made and no turn is started.

The `/help/setup` page states failures in one plain line (`Setup help is
unavailable right now because the help service cannot be reached…`, or `Your
last message did not get an answer. You can retry.`). Operator diagnosis comes
from structured logs carrying `cause`, `dependency=whagent-net`,
`leaflab_user_id` and sometimes `grpc_code` — never message text or secrets.
The per-dependency setup steps and missing-dependency symptoms are in
[`../SETUP-HELP.md`](../SETUP-HELP.md).

## Dedicated grant client (`grantflow`)

When `GRANT_OIDC_CLIENT_ID` is set and differs from `OIDC_CLIENT_ID`,
`leaflab-ui` initializes `libs/go/grpcauth/grantflow.Consent` using
`OIDC_ISSUER` and registers the callback path extracted from
`GRANT_REDIRECT_URI` (defaulting to `/agents/consent/callback`). Enabling
`grantflow` requires the `grpcauth_delegated_grant` table to exist in Postgres.

Otherwise the grant client counts as unconfigured and the UI's client is never
used in its place. Under `AUTH_MODE=oidc` this disables agent and export
access: `/authorize`, `/token` and `/register` answer `503`, `GET
/api/v1/export` answers `503`, and `/agents` and `/notebooks` say so.

## Board events

The board page's overview, sensor changes and edit views hold an SSE stream
(`GET /boards/{board_id}/events`). The UI consumes the `leaflab-events` topic
exchange through its own auto-delete, server-named queue and re-renders the
page's status region on each event and every 8 s. With `RABBITMQ_URL` unset, or
the broker unreachable or refusing access, pages still work and update on the
8 s heartbeat alone; connection failures are logged and retried.

The broker user needs, on that vhost: **configure** on `leaflab-events` and
`amq\.gen.*`, **write** on `amq\.gen.*`, **read** on `leaflab-events` and
`amq\.gen.*`. `amqps://` URLs honour the `RABBITMQ_SSL_VERIFY`,
`RABBITMQ_CA_CERT_PATH` and `RABBITMQ_TLS_SERVER_NAME` variables (see
`../processor/ENV.md`). A proxy in front of the UI must not buffer
`text/event-stream` responses.

## Two OIDC clients

This UI's OIDC client (`OIDC_CLIENT_ID` above) is separate from
`leaflab-api`'s own (`leaflab/api/ENV.md`'s `GRPC_OIDC_CLIENT_ID`). For
gRPC calls to `leaflab-api`'s three fenced read RPCs to succeed when
`GRPC_AUTH_MODE=oidc`, **this UI's client must be configured so a
signed-in user's access token includes `leaflab-api`'s client ID in its
`aud` claim** — otherwise every call to `ListBoardsWithState`,
`GetBoardDetail`, and `GetSensorReadingHistory` is rejected with
`codes.Unauthenticated` even from a legitimately signed-in user. See
`libs/go/grpcauth/KEYCLOAK.md`.

## Verified email and sharing rollout

`leaflab_user.email_verified` (migration 044) is written on every web sign-in
from the identity provider's `email_verified` claim; absent or non-true counts
as unverified, and later sign-ins update it both ways. **Production sharing
prerequisite:** the production sign-in service must send a verified-email flag
on the LeafLab web UI sign-in (confirmed by M15-01); existing accounts stay
unverified and must sign in once after upgrade before they can be shared with.
Local dev provides two verified users, `dev-user` (`dev@localhost`) and
`dev-friend` (`friend@localhost`); see `../Tiltfile` and "Local development"
in `README.md` for switching to the second user under `AUTH_MODE=none` only.

## M1 auth posture (FR1)

Being authenticated is the only requirement any route in this UI enforces.
There is no role check, no `leaflab_user_role` lookup, and no ownership
filter anywhere — authorization is out of scope until M2. `AUTH_MODE=none`
stays available for local development; since nothing at runtime
distinguishes "deployed" from "local", the requirement on deployed
environments is that **no deployed configuration enables `AUTH_MODE=none`**.

Standard `libs/go/logging` environment auto-detection also applies
(`APP_NAME`, `APP_DOMAIN`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_*_DISABLED`,
etc.) — see that package's doc comment for the full list.

## Public export endpoint (`GET /api/v1/export`)

`GET /api/v1/export` is exposed outside browser session middleware so scripts
and notebooks can download raw readings over HTTPS with a single request:

- **Auth:** `Authorization: Bearer <token>` header only. URL query credentials
  (`token`, `access_token`, `api_key`, `key`, `authorization`), missing or
  invalid credentials, missing origins, and agent (`sign_in`) credentials are
  refused. Only `named` and `self_serve` credential origins are accepted.
- **Token exchange:** Verified credentials are exchanged via `grantflow` for a
  read-only grant-client JWT forwarded to `leaflab-api.ExportReadings`.
- **Audit:** Refused auth and parameter requests are recorded in
  `leaflab_export_audit` with unknown fields left `NULL`; raw credentials are
  never persisted.
- **Query parameters:**
  - `format` (required): `csv` or `parquet`
  - Filters (at least one required; repeatable or comma-separated): `sensor_id`,
    `region_id`, `board_id`, `sensor_type`
  - Window (mutually exclusive): `period` (`today`, `yesterday`, `this_week`,
    `last_week`, `this_month`, `last_month`) **or** both `from` and `to`
    (RFC3339 or Unix seconds)
  - `time_zone` (optional): IANA time zone name
- **Response headers:** `Content-Type` (`text/csv` or
  `application/vnd.apache.parquet`), `Content-Disposition`, `Cache-Control:
  no-store`, `X-Export-Range-Start`, `X-Export-Range-End`, and
  `X-Export-Time-Zone`.
- **Error handling:** gRPC `ResourceExhausted` maps to HTTP `429 Too Many
  Requests` with `Retry-After: 5`; `InvalidArgument` maps to `400`; `NotFound`
  maps to `404`. Mid-stream errors after headers are sent abort the HTTP
  response (`http.ErrAbortHandler`) so clients never mistake a truncated
  download for a clean EOF.
