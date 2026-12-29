# leaflab-api — Environment Variables

> Read this when configuring, deploying, or debugging `leaflab-api`.

## Server (`leaflab-api`)

| Variable | Default | Description |
|----------|---------|--------------|
| `PORT` | `50051` | gRPC listen port |
| `RABBITMQ_URL` | `amqp://guest:guest@localhost:5672/` | AMQP URL, used to publish `DeviceConfig` pushes |
| `PG_DATABASE_URL` | `""` | PostgreSQL connection string |
| `GRPC_AUTH_MODE` | `none` | `none` or `oidc` — see `libs/go/grpcauth`. `none` is the local-development and integration-test default; `leaflab/Tiltfile` sets no OIDC config and relies on it. |
| `GRPC_OIDC_ISSUER` | `""` | Keycloak/OIDC realm URL; required when `GRPC_AUTH_MODE=oidc` |
| `FIRMWARE_S3_BUCKET` | `""` | Bucket for dev firmware images. Required for `RequestDevUpload`; when unset the RPC returns `FailedPrecondition` and a WARN is logged at startup |
| `FIRMWARE_S3_REGION` | `us-east-1` | S3 region |
| `FIRMWARE_S3_ENDPOINT` | `""` | Internal S3 endpoint (MinIO/OVH) |
| `FIRMWARE_S3_PUBLIC_ENDPOINT` | `""` | Endpoint the developer workstation reaches; presigned PUTs use it when set, else the internal endpoint |
| `FIRMWARE_S3_PUBLIC_PATH_STYLE` | `false` | `true` for path-style presigned URLs (MinIO) |
| `FIRMWARE_S3_ACCESS_KEY` / `FIRMWARE_S3_SECRET_KEY` | `""` | Static credentials (MinIO); else default AWS chain |
| `GRPC_OIDC_CLIENT_ID` | `""` **This API's own** client/audience, not the UI's. `grpcauth` validates that an incoming token's `aud` includes this value, so a token minted for a different client (e.g. the leaflab UI) is rejected here unless the UI's client is configured to include this API in its access token's audience. See `libs/go/grpcauth/KEYCLOAK.md`'s audience-mapper step. |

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

A missed import is caught up by calling `ImportFirmwareRelease` again; there is
no background polling.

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

## What's authenticated (NFR2)

Every RPC in `api.proto` requires a valid, correctly-audienced access token
when `GRPC_AUTH_MODE=oidc`. M1 fenced only its three read RPCs
(`ListBoardsWithState`, `GetBoardDetail`, `GetSensorReadingHistory`) and M2
brought the legacy three (`PushDeviceConfig`, `GetDeviceConfig`,
`ListBoards`) plus the ownership screen inside the fence — the operator's
`grpcurl`-based config-push path (`leaflab/scripts/push-config.sh`) needs a
token under OIDC mode (under Tilt's `GRPC_AUTH_MODE=none` it keeps working
unchanged). M3's region lifecycle RPCs (`CreateRegion`, `RenameRegion`,
`ReparentRegion`) are fenced the same way. A newly added RPC defaults to
unauthenticated unless it is deliberately listed. The allowlist lives in
`leaflab/api/auth.go` (`authenticatedMethods`); it is not derived from
`libs/go/grpcauth`, which has no per-method policy (see
`leaflab/api/auth.go`'s doc comment for why that library is not extended).

### API tokens

Under `GRPC_AUTH_MODE=oidc` (and `none`, where tokens are still checked), a
bearer that is not a Keycloak JWT is an opaque API token minted in the LeafLab
UI (`leaflab/apitoken`, table `leaflab_api_token`, migration 021). It is
accepted only on `ListBoards`, `RequestDevUpload`, `QueueDevOffer` and
`GetBoardFirmwareStatus`; every other RPC, and every streaming RPC, refuses it
with `PermissionDenied` before the token is checked. Tokens are stored as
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

Standard `libs/go/logging` environment auto-detection also applies
(`APP_NAME`, `APP_DOMAIN`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_*_DISABLED`,
etc.) — see that package's doc comment for the full list.
