# leaflab-api — Environment Variables

> Read this when configuring, deploying, or debugging `leaflab-api`.

## Server (`leaflab-api`)

| Variable | Default | Description |
|----------|---------|--------------|
| `PORT` | `50051` | gRPC listen port |
| `RABBITMQ_URL` | `amqp://guest:guest@localhost:5672/` | AMQP URL, used to publish `DeviceConfig` pushes |
| `PG_DATABASE_URL` | `""` | PostgreSQL connection string |
| `GRPC_AUTH_MODE` | `none` | `none` or `oidc` — see `libs/go/grpcauth`. `none` is the local-development and integration-test default; `leaflab/Tiltfile` sets no OIDC config and relies on it. |
| `GRPC_OIDC_ISSUER` | `""` (local Tilt: `dev-issuer`) | Keycloak/OIDC realm URL; required when `GRPC_AUTH_MODE=oidc`. Also required for whagent-net claim callers: a claim's `sub_iss` must equal it, so with setup help on it must be byte-identical to leaflab-ui's `OIDC_ISSUER` and whagent-net `api`'s `WHAGENT_OIDC_ISSUER`. Unset leaves every claim refused (startup WARN `LEAFLAB_API_WHAGENT_* or GRPC_OIDC_ISSUER unset: whagent-net claims are refused`; per-call log `cause=whagent_auth_not_configured`); a different value logs `cause=claim_subject_issuer_mismatch`. |
| `GRPC_WRITE_CLIENT_IDS` | `""` (local Tilt: `leaflab-ui-local`) | Comma-separated OIDC `azp` (client ID) values permitted to invoke write (or unclassified) RPCs. Required non-empty when `GRPC_AUTH_MODE=oidc`; in `none` mode, empty exempts writes, and a set list applies to `LEAFLAB_DEV_WEB_CLIENT_ID` dev claims. Checked regardless of user roles. |
| `GRPC_GRANT_CLIENT_ID` | `""` | OIDC `azp` of the login client used for agent and export grants. Every write from it is refused with `PermissionDenied`, whatever the user's roles. Set it to the same value as `GRANT_OIDC_CLIENT_ID` on `leaflab-ui` and `leaflab-mcp`; startup fails if it is also listed in `GRPC_WRITE_CLIENT_IDS`. |
| `GRPC_WEB_CLIENT_ID` | `""` (local Tilt: `leaflab-ui-local`) | OIDC `azp` of the LeafLab web UI's own login client. The `x-leaflab-support-access` metadata is honoured only from a human web sign-in whose `azp` equals this value; every other caller ignores it. Must be listed in `GRPC_WRITE_CLIENT_IDS` and must not equal `GRPC_GRANT_CLIENT_ID` (startup fails otherwise). Unset under `oidc` leaves admin support access off; deployed values set it to the UI's `OIDC_CLIENT_ID`. In `none` mode dev claims carry no `azp` unless `LEAFLAB_DEV_WEB_CLIENT_ID` is set. |
| `LEAFLAB_DEV_WEB_CLIENT_ID` | `""` (local Tilt: `leaflab-ui-local`) | Opt-in declared web login client for local dev only. When set, `GRPC_AUTH_MODE=none` dev claims carry this value as `azp`, so `IsWebUISignIn` recognises the local web UI and admin support access works under Tilt. Validated like `GRPC_WEB_CLIENT_ID`: must be listed in `GRPC_WRITE_CLIENT_IDS` and must not equal `GRPC_GRANT_CLIENT_ID` (startup fails otherwise). Ignored outside `GRPC_AUTH_MODE=none`; API tokens, grants, service accounts and agent/MCP callers stay false in `IsWebUISignIn`. |
| `FIRMWARE_S3_BUCKET` | `""` | Bucket for dev firmware images. Required for `RequestDevUpload`; when unset the RPC returns `FailedPrecondition` and a WARN is logged at startup |
| `FIRMWARE_S3_REGION` | `us-east-1` | S3 region |
| `FIRMWARE_S3_ENDPOINT` | `""` | Internal S3 endpoint (MinIO/OVH) |
| `FIRMWARE_S3_PUBLIC_ENDPOINT` | `""` | Endpoint the developer workstation reaches; presigned PUTs use it when set, else the internal endpoint |
| `FIRMWARE_S3_PUBLIC_PATH_STYLE` | `false` | `true` for path-style presigned URLs (MinIO) |
| `FIRMWARE_S3_ACCESS_KEY` / `FIRMWARE_S3_SECRET_KEY` | `""` | Static credentials (MinIO); else default AWS chain |
| `GRPC_OIDC_CLIENT_ID` | `""` **This API's own** client/audience, not the UI's. `grpcauth` validates that an incoming token's `aud` includes this value, so a token minted for a different client (e.g. the leaflab UI) is rejected here unless the UI's client is configured to include this API in its access token's audience. See `libs/go/grpcauth/KEYCLOAK.md`'s audience-mapper step. |
| `LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED` | `false` (local Tilt: `true`) | Allows claim callers to propose approval-gated setup changes (`ProposeSetupChange`). While false, propose stays refused; every other write RPC stays refused to claim callers regardless. Approve/decline are always refuse-only for claim callers. **Every non-local environment keeps this `false` until the enable gate in [`../SETUP-HELP.md`](../SETUP-HELP.md) is confirmed by a person**; only `leaflab/Tiltfile` (local) defaults it on. |

## Firmware releases (M7a)

`ImportFirmwareRelease` copies one App Registry build into LeafLab;
`WithdrawFirmwareRelease` withdraws it. The server starts without any of the
variables below: import then fails with `FailedPrecondition` naming what is
missing, and everything else, withdraw included, keeps working.

| Variable | Default | Description |
|----------|---------|-------------|
| `APP_REGISTRY_ADDRESS` | `""` | `app-registry-api` host:port that import reads from; unset disables import. TLS follows the `GRPC_USE_TLS` family (auto on `:443`) |
| `APP_REGISTRY_AUTH_MODE` | `none` | `none` or `oidc`, for calls to the registry |
| `APP_REGISTRY_OIDC_TOKEN_URL` | `""` | Keycloak token endpoint; required under `oidc` |
| `APP_REGISTRY_CLIENT_ID` / `APP_REGISTRY_CLIENT_SECRET` | `""` | LeafLab's confidential client for reading the registry. It needs no registry role, only a token the registry accepts |
| `FIRMWARE_REGISTRY_OWNER` | `leaflab/sensorboard` | `<domain>/<app>` whose builds are imported |

Imported images are copied into `FIRMWARE_S3_BUCKET` under
`leaflab/firmware/releases/`; an unset bucket also disables import. The
registry's download URL must be reachable from this server.

The production public keys are not configuration: the build embeds them from
`firmware/network/signing_keys.cc`, so server and firmware cannot differ. A key
rotation needs this server rebuilt and deployed before builds signed with the
new key are imported.

A missed import is caught up by calling `ImportFirmwareRelease` again; imports
are not polled.

### Promotions

Boards without dev updates are offered only what App Registry promotion allows
(`leaflab/ARCHITECTURE.md`, "Promotion gate"). `leaflab-api` reads the history
with the `APP_REGISTRY_*` settings above. All of these are optional: the server
starts without them, and with the registry or its broker unreachable.

| Variable | Default | Description |
|----------|---------|-------------|
| `APP_REGISTRY_ENVIRONMENT` | `""` | App Registry environment key this deployment follows (`dev` or `prod`). Unset, or no `APP_REGISTRY_ADDRESS`: nothing is read, so only boards with dev updates on are offered new releases |
| `APP_REGISTRY_EVENTS_URL` | `""` | AMQP URL of App Registry's broker and vhost, for promotion events. TLS follows the `RABBITMQ_*` TLS variables. Unset: the backup re-read only |
| `APP_REGISTRY_EVENTS_QUEUE` | `leaflab-api.promotions` | Name prefix of this process's private, auto-deleted event queue |
| `APP_REGISTRY_SYNC_INTERVAL` | `10m` | Backup re-read interval |

The broker user needs, on App Registry's vhost: configure and write on
`<prefix>.*` queues, read on those and on the `app-registry.htmxsse` exchange,
and topic read `^promotion\.`. It declares no exchange.

### Release CI identity

The release workflow calls as a Keycloak service account (client credentials)
whose token has this API's `aud` and the realm role
`leaflab-firmware-publisher`. Give the role to no human or other client.
`ImportFirmwareRelease` requires it; `WithdrawFirmwareRelease` accepts it or a
LeafLab `admin`. Under `GRPC_AUTH_MODE=none` the dev identity is not a service
account, so import is refused; withdraw works with a LeafLab `admin` grant.

### Release workflow settings

After App Registry records a `leaflab/sensorboard` build,
`.github/workflows/release-firmware.yml` asks the `dev` and `prod` LeafLab
environments to import it, using `//leaflab/firmwareimport`. An environment
missing any setting below is skipped with a warning on the run. `<ENV>` is
`DEV` or `PROD`.

| Name | Kind | Value |
|------|------|-------|
| `LEAFLAB_API_ADDRESS_<ENV>` | Repo variable | `leaflab-api` gRPC host:port reachable from GitHub runners. TLS is required (the client will not send its token in plaintext) and is enabled by a `:443` address |
| `LEAFLAB_AUTH_TOKEN_URL_<ENV>` | Repo variable | Keycloak token endpoint of that environment's realm |
| `LEAFLAB_FIRMWARE_PUBLISHER_CLIENT_SECRET_<ENV>` | Repo secret | Secret of Keycloak client `leaflab-firmware-publisher-<dev\|prod>` |

Each client is confidential with service accounts only, holds the realm role
`leaflab-firmware-publisher`, and has an audience mapper adding that
`leaflab-api`'s `GRPC_OIDC_CLIENT_ID` to `aud`. The environment's `leaflab-api`
must run with `GRPC_AUTH_MODE=oidc` and have import configured (above).

## What's authenticated

Every `LeafLabAPI` RPC is **closed by default**: it rejects unauthenticated
calls with `codes.Unauthenticated` unless explicitly listed in `publicMethods`
(`leaflab/api/auth.go`). Currently `publicMethods` contains no `LeafLabAPI`
RPCs — only gRPC reflection (`grpc.reflection.v1alpha` and
`grpc.reflection.v1`) remains reachable without credentials.

Every RPC is also classified in `methodAccess` as `accessRead` or
`accessWrite`. Any RPC absent from `methodAccess` defaults to `accessWrite`.
When `GRPC_AUTH_MODE=oidc`, write RPCs require the caller's OIDC `azp`
(`Claims.ClientID`) to appear in `GRPC_WRITE_CLIENT_IDS` regardless of user
roles; otherwise they are rejected with `codes.PermissionDenied`. Opaque API
tokens are scoped by `apiTokenMethods` instead of `azp`. `GRPC_AUTH_MODE=none`
is exempt from the `GRPC_WRITE_CLIENT_IDS` requirement.

Audited support access (M16) adds `StartSupportAccess`, `EndSupportAccess`,
`GetActiveSupportAccess`, `FindSupportUsers`, `ListSupportTrail`,
`GetSupportNotice` and `MarkSupportTrailOpened`. None accepts an API token,
agent/export/notebook credential or grant-client sign-in: the three write RPCs
are in `apitoken.CredentialDenied` and the reads are not in `apiTokenMethods`.
The support-wide read widening is honoured only when `GRPC_WEB_CLIENT_ID` is
set and the request's web sign-in `azp` matches it. In `none` mode dev claims
carry no `azp` unless `LEAFLAB_DEV_WEB_CLIENT_ID` declares the local dev web
client (see [`../SUPPORT-ACCESS.md`](../SUPPORT-ACCESS.md)).

### API tokens

Under `GRPC_AUTH_MODE=oidc` (and `none`, where tokens are still checked), a
bearer that is not a Keycloak JWT is an opaque API token minted in the LeafLab
UI (`leaflab/apitoken`, table `leaflab_api_token`, migration 021). It is
accepted only on the reads `ListBoards`, `ListBoardsWithState`,
`GetBoardDetail`, `ListSensors`, `GetRegionTree`, `ListChipTypes`, `GetSensorChange`,
`ListSensorChanges`, `GetSensorWiringHistory`, `GetEnrolmentCodeStatus` and
`GetBoardFirmwareStatus`, and the changing calls in `apitoken.CredentialWrites`
(`PushDeviceConfig`, `RequestDevUpload`, `QueueDevOffer`, `AddSensorChip`,
`RewireChip`, `RenameBoard`, `RenameSensor`, `RetireSensor`, `PlaceSensor`,
`SetBoardRegion`,
`CreateEnrolmentCode`, `CreateRepairCode`, `CreateRegion`, `RenameRegion`,
`ReparentRegion`). Board, sensor, sensor-change and wiring-history reads return only the
owner's boards; another owner's board or sensor is `NotFound`, as an unknown id is. Every other RPC, and every streaming RPC, refuses it with `PermissionDenied` before
the token is checked. The per-user setup-agent change setting (`GetSetupAgentSettings`,
`SetSetupAgentChanges`) is never accepted from an API token, agent credential or
whagent claim: only the user's own signed-in web UI OIDC token may read or change it. A token never does more than its owner: board and sensor
calls need the owner to own the board (no admin bypass), location calls need
the owner to own the location. `apitoken.CredentialDenied`
(reassign or clear a board's owner; import, withdraw or approve firmware) is
refused for every token, whatever its owner's roles. The changing calls also
require a
credential with **change access** (column `change_access`, migration 033); one
without it is refused with `PermissionDenied` naming the missing change access.
Credentials are read-only unless their owner grants it in the web UI: when
creating a token on `/tokens`, or per agent on `/agents`. Only those two
origins (`tokens_page`, `sign_in`) can hold it (CHECK constraint); notebook and
self-serve credentials never do. Withdrawing it refuses the next write. No RPC
or MCP tool grants it. Tokens are stored as
SHA-256 hashes, and the caller acts as the token owner's OIDC sub. No env var
configures this; the table must exist before the server starts.

### Two OIDC clients

Because `GRPC_OIDC_CLIENT_ID` is this API's own audience, an operator turning
on `GRPC_AUTH_MODE=oidc` must provision **two** OIDC clients in Keycloak: one
for the leaflab UI (or whatever caller obtains the user's token) and one for
this API. The UI's client must be configured so a signed-in user's access
token names this API's client ID in its `aud` claim — otherwise every call to
the three fenced RPCs is rejected with `codes.Unauthenticated` even from a
legitimately signed-in user. See `libs/go/grpcauth/KEYCLOAK.md`.

## whagent-net claims

`leaflab-api` accepts a whagent-net claim (`//libs/go/whagent`) as a bearer
credential from `leaflab-mcp` and verifies it against whagent-net's JWKS.
All three settings are required; any unset refuses every claim.

| Variable | Default | Description |
|----------|---------|-------------|
| `LEAFLAB_API_WHAGENT_JWKS_URL` | `""` (local Tilt: `http://whagent-net-api.whagent-net-local-dev.svc.cluster.local:8090/.well-known/jwks.json`) | whagent-net `api`'s JWKS endpoint; verified claim signatures must match it. Unset refuses every claim (`cause=whagent_auth_not_configured`); unreachable/wrong logs `cause=claim_invalid_signature_or_jwks_unreachable`. |
| `LEAFLAB_API_WHAGENT_ISSUER` | `""` (local Tilt: `whagent-net`) | whagent-net's own `iss` value (`WHAGENT_ISSUER`, never a Keycloak realm URL); a claim's `iss` must equal it byte-for-byte with `leaflab-mcp`'s `LEAFLAB_MCP_WHAGENT_ISSUER`. Unset refuses every claim (`cause=whagent_auth_not_configured`); a different value logs `cause=claim_unknown_issuer`. |
| `LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE` | `""` (local Tilt: `http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/`) | `leaflab-mcp`'s public claim URL; a claim's `aud` must contain it and the agent definition's `server_url` equals it verbatim (trailing slash included). Unset refuses every claim (`cause=whagent_auth_not_configured`); a different value logs `cause=claim_wrong_audience`. |

All three `LEAFLAB_API_WHAGENT_*` settings plus `GRPC_OIDC_ISSUER` must be set for claim callers to be accepted; if any is unset every claim is refused. A verified claim maps its `(sub_iss, sub)` to `leaflab_user.oidc_sub` only when `sub_iss` equals `GRPC_OIDC_ISSUER`. Claim callers are read-only: only the explicit read RPC allowlist in `leaflab/api/whagent_auth.go` is accepted, every write and every enrolment-code, re-pair-code, firmware, ownership and credential action is refused with a message to use LeafLab's pages, and claim callers never get admin access. With `LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED=true`, claim callers may additionally call `ProposeSetupChange` (and read their own proposals), while every other write stays refused; approving or declining is never allowed from a claim. An identity with no `leaflab_user` row is an explicit error, not an empty result.

Every claim refusal logs `whagent claim refused` (logger `whagent_auth`) with `cause` and emits a `whagent.claim.refused` span attribute `whagent.claim.refusal_cause`; no token, arguments or message text is logged. Causes include `whagent_auth_not_configured`, `claim_invalid_signature_or_jwks_unreachable`, `claim_wrong_audience`, `claim_expired`, `claim_missing_field`, `claim_unknown_issuer`, `claim_verification_failed`, `claim_subject_issuer_mismatch`, `claim_write_refused`, `claim_read_not_allowed`, `claim_denied_action` and `claim_stream_refused`. The per-environment wiring steps and missing-dependency symptoms are in [`../SETUP-HELP.md`](../SETUP-HELP.md).

Standard `libs/go/logging` environment auto-detection also applies
(`APP_NAME`, `APP_DOMAIN`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_*_DISABLED`,
etc.) — see that package's doc comment for the full list.
