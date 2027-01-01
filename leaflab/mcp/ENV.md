# leaflab-mcp Environment Variables

`leaflab-mcp` is configured exclusively through environment variables.

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `LEAFLAB_MCP_ADDR` | No | `:8082` | TCP listen address for the stateless streamable-HTTP MCP server. |
| `PG_DATABASE_URL` | Yes | — | Postgres connection URL backing the `leaflab_api_token` credential store (migration 021/028). |
| `LEAFLAB_API_URL` | No | `leaflab-api:50051` | gRPC endpoint for `leaflab-api`. |
| `GRPC_AUTH_MODE` | No | `none` (local Tilt: `oidc`) | gRPC auth forwarding mode passed to `grpcauth.NewUserTokenDialOption` (`none` or `oidc`). A per-request user token (verified sign-in credential or whagent-net claim) is forwarded to `leaflab-api` in either mode. |
| `MCP_PUBLIC_URL` | No (set in deployed envs) | — | Public HTTPS host/URL of `leaflab-mcp` (e.g. `https://mcp.leaflab.whalenet.app`). Advertised as `resource` in `/.well-known/oauth-protected-resource` and in `WWW-Authenticate` `401` challenges when paired with `MCP_AUTH_SERVER_URL`. Unset omits the discovery endpoint. |
| `MCP_AUTH_SERVER_URL` | No (set in deployed envs) | — | Public URL of `leaflab-ui` serving `libs/go/auth`'s OAuth2 authorization server (`/authorize`, `/token`, `/register`, `/.well-known/oauth-authorization-server`). Advertised in `authorization_servers` at `/.well-known/oauth-protected-resource`. |
| `OIDC_ISSUER` | No (set when `grantflow` enabled) | — | OIDC provider realm URL used by `grantflow.Exchanger` to exchange verified `sign_in` credentials for grant-client JWTs sent to `leaflab-api`. |
| `GRPC_OIDC_CLIENT_ID` | No (`GRANT_OIDC_CLIENT_ID`) | — | Expected OIDC audience (`aud`) when verifying exchanged grant-client JWTs. |
| `GRANT_OIDC_CLIENT_ID` | No (required for agent access under OIDC) | — | Agent login client ID for `libs/go/grpcauth/grantflow` token exchange (fallback: `GRANT_CLIENT_ID`). Must differ from `UI_OIDC_CLIENT_ID`. |
| `UI_OIDC_CLIENT_ID` | No (required for agent access under OIDC) | — | `leaflab-ui`'s `OIDC_CLIENT_ID`, used only to check the grant client is not the same one. |
| `GRANT_OIDC_CLIENT_SECRET` | No | — | Client secret for `GRANT_OIDC_CLIENT_ID` (fallback: `GRANT_CLIENT_SECRET`). |
| `GRANT_REDIRECT_URI` | No | — | Redirect URI configured on the grant client. |
| `GRANT_ENCRYPTION_KEY` | No | — | Secret used to derive the encryption key for reading stored delegated grants from `grpcauth_delegated_grant`. |
| `LOG_LEVEL` | No | `info` | Minimum log level (`debug`, `info`, `warn`, `error`). |
| `LEAFLAB_MCP_WHAGENT_JWKS_URL` | No (required for whagent-net claim callers) | — (local Tilt: `http://whagent-net-api.whagent-net-local-dev.svc.cluster.local:8090/.well-known/jwks.json`) | JWKS URL of whagent-net's claim signing keys (`whagent-net api`'s `/.well-known/jwks.json`). Unset (any of the three unset) refuses every claim with HTTP 401 `this whagent claim is not accepted here` and WARN log `whagent claim refused` `cause=whagent_auth_not_configured`. An unreachable/wrong endpoint logs `cause=claim_invalid_signature_or_jwks_unreachable`. |
| `LEAFLAB_MCP_WHAGENT_ISSUER` | No (required for whagent-net claim callers) | — (local Tilt: `whagent-net`) | Expected `iss` of a whagent-net claim; must equal whagent-net's `WHAGENT_ISSUER` and `leaflab-api`'s `LEAFLAB_API_WHAGENT_ISSUER` byte-for-byte. Unset gives `cause=whagent_auth_not_configured`; a different value gives `cause=claim_unknown_issuer`. |
| `LEAFLAB_MCP_WHAGENT_AUDIENCE` | No (required for whagent-net claim callers) | — (local Tilt: `http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/`) | This server's claim audience. The `leaflab-setup-help` agent definition's `server_url` and `leaflab-api`'s `LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE` must equal it verbatim (trailing slash included). Unset gives `cause=whagent_auth_not_configured`; a different value gives `cause=claim_wrong_audience`. |
| `LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED` | No | `false` (local Tilt: `true`) | When `true`, offers a whagent-net claim caller the approval-gated setup change tools `get_board_configuration`, `propose_board_change` and `get_board_change_status`. Off: no change tool is offered to a claim caller, and a direct call is refused pointing to LeafLab pages. Existing direct write tools stay unavailable to claim callers either way. **Every non-local environment keeps this `false` until the enable gate in [`../SETUP-HELP.md`](../SETUP-HELP.md) is confirmed by a person**; only `leaflab/Tiltfile` (local) defaults it on. |

## OAuth Discovery

When both `MCP_PUBLIC_URL` and `MCP_AUTH_SERVER_URL` are set, `leaflab-mcp` serves unauthenticated RFC 9728 protected-resource metadata at `/.well-known/oauth-protected-resource`, returning JSON with:

- `resource`: `MCP_PUBLIC_URL` (trailing slash trimmed)
- `authorization_servers`: `[MCP_AUTH_SERVER_URL]` (trailing slash trimmed)
- `bearer_methods_supported`: `["header"]`
- `resource_name`: `"LeafLab MCP"`

Unauthenticated or failed requests receive `WWW-Authenticate: Bearer resource_metadata="<MCP_PUBLIC_URL>/.well-known/oauth-protected-resource"`.

## Delegated Grant Exchange (`grantflow`)

With `GRPC_AUTH_MODE=oidc` or `OIDC_ISSUER` set, agent access needs `OIDC_ISSUER`, `UI_OIDC_CLIENT_ID` and a `GRANT_OIDC_CLIENT_ID` that differs from it; otherwise every authenticated request is answered `503` saying agent access is unavailable. When configured, `leaflab-mcp` exchanges each verified `sign_in` credential's subject for a short-lived grant-client JWT via `libs/go/grpcauth/grantflow.Exchanger` before calling `leaflab-api`. The OAuth2 authorization server and one-time Keycloak consent flow live in `leaflab-ui` (see [`../ui/ENV.md`](../ui/ENV.md)).

## whagent-net Claim Callers

When all three `LEAFLAB_MCP_WHAGENT_*` variables are set, a bearer whose unverified `iss` matches `LEAFLAB_MCP_WHAGENT_ISSUER` is treated as a whagent-net claim: verified against `LEAFLAB_MCP_WHAGENT_JWKS_URL` and `LEAFLAB_MCP_WHAGENT_AUDIENCE`, then forwarded to `leaflab-api` as the credential. Claim callers are offered and may call only tools in `claimToolAllowlist`; every other tool is filtered from `tools/list` and refused on `tools/call`.

Every refusal logs `whagent claim refused` (logger `whagent_auth`) with `cause` and emits a `whagent.claim.refused` span attribute `whagent.claim.refusal_cause`; no token, tool arguments or message text is logged. The causes are `whagent_auth_not_configured`, `claim_invalid_signature_or_jwks_unreachable`, `claim_wrong_audience`, `claim_expired`, `claim_missing_field`, `claim_unknown_issuer`, `claim_verification_failed`, `claim_tool_not_allowed` and `claim_secret_tool_refused`. The full cross-domain setup and missing-dependency symptoms are in [`../SETUP-HELP.md`](../SETUP-HELP.md).

## Observability

Standard OpenTelemetry environment variables are handled automatically by `libs/go/logging`:

- `OTEL_EXPORTER_OTLP_ENDPOINT` — OTLP collector endpoint for logs and traces.
- `OTEL_EXPORTER_OTLP_HEADERS` — optional headers for the OTLP exporter.
- `OTEL_SDK_DISABLED` — set to `true` to disable OpenTelemetry export.
